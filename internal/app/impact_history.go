package app

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"

	"bluesoc/internal/model"
	"bluesoc/internal/ruleimpact"
	"bluesoc/internal/team"
)

const (
	impactPageRows  = 256
	impactPageBytes = 2 << 20
)

type impactPage struct {
	data, cursor string
	count        int
}

func impactPageBudget(service bool) int {
	if service {
		// Account for one prefetched page as well as the page being decoded.
		return impactPageBytes / 2
	}
	return impactPageBytes
}

// Read one indexed page per SQLite call. A cancellable query otherwise
// switches goroutines for every row. The fixed-width UTC key preserves
// bytewise ID order at a timestamp and includes the lower boundary.
func (s *Store) readImpactPages(ctx context.Context, c impactCheck, ceiling int64, from, to string, visit func(impactPage) error) error {
	const header = `SELECT coalesce(group_concat(data,char(10)),''),count(*),count(data),coalesce(max(cursor),'') FROM (`
	query := header + `
   SELECT CASE WHEN octet_length(e.data)<=?7 THEN e.data END AS data,e.ts||e.id AS cursor
   FROM events e WHERE e.w=?1 AND e.rowid<=?2
   AND (e.ts,e.id)>(?3,?4) AND e.ts<=?5 ORDER BY e.ts,e.id LIMIT ?6)`
	limit, budget := impactPageRows, impactPageBudget(c.Service != "")
	if c.Service != "" {
		query = header + `
   SELECT CASE WHEN octet_length(e.data)<=?7 THEN e.data END AS data,i.ts||i.id AS cursor
   FROM service_events i INDEXED BY service_order JOIN events e ON e.w=i.w AND e.id=i.id
   WHERE i.w=?1 AND i.sid=?8 AND i.rowid<=?2 AND (i.ts,i.id)>(?3,?4) AND i.ts<=?5
   AND (i.iid IN ('example-nginx','example-app'))=?9
   ORDER BY i.ts,i.id LIMIT ?6)`
	}
	var id string
	scanned := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		args := []any{c.Workspace, ceiling, from, id, to, limit, budget/limit - 1}
		if c.Service != "" {
			args = append(args, c.Service, c.Training)
		}
		var page impactPage
		var valid int
		if err := s.DB.QueryRowContext(ctx, query, args...).Scan(&page.data, &page.count, &valid, &page.cursor); err != nil {
			return err
		}
		// Never consume a page if SQLite excluded large records from the
		// aggregate. Retry at the same key with more bytes per record.
		if page.count != valid {
			if limit <= 1 {
				return impactStale
			}
			limit /= 2
			continue
		}
		if page.count == 0 {
			return nil
		}
		if len(page.cursor) <= len(eventTimeLayout) || len(page.data) > budget {
			return impactStale
		}
		if err := visit(page); err != nil {
			return err
		}
		scanned += page.count
		if page.count < limit || scanned > ruleimpact.MaxEvents {
			return nil
		}
		from, id = page.cursor[:len(eventTimeLayout)], page.cursor[len(eventTimeLayout):]
		// An isolated wide record should not shrink every later page. Grow
		// cautiously on sparse pages. The next query still enforces its
		// per-row byte ceiling before handing off any results.
		if limit < impactPageRows && len(page.data) <= budget/4 {
			limit *= 2
		}
	}
}

func (s *Store) impactHistory(ctx context.Context, c impactCheck, in ruleimpact.Input, ceiling int64) (ruleimpact.Report, error) {
	cmp, err := ruleimpact.New(ctx, in)
	if err != nil {
		return ruleimpact.Report{}, err
	}
	from, to := "", "~"
	if in.From != "" {
		at, _ := time.Parse(time.RFC3339Nano, in.From)
		from = serviceStamp(at)
	}
	if in.To != "" {
		at, _ := time.Parse(time.RFC3339Nano, in.To)
		to = serviceStamp(at)
	}
	var first, last string
	consume := func(page impactPage) error {
		// The store writes one compact JSON object per record. Encoded
		// newlines in a field cannot be mistaken for page separators.
		if strings.Count(page.data, "\n") != page.count-1 {
			return impactStale
		}
		decoder := json.NewDecoder(strings.NewReader(page.data))
		decoder.UseNumber()
		events := make([]model.Event, page.count)
		for i := range events {
			if err := ctx.Err(); err != nil {
				return err
			}
			event := &events[i]
			if decoder.Decode(event) != nil {
				return impactStale
			}
			if c.Service != "" && (event.Host != c.Service || trainingEvent(*event) != c.Training || event.Attrs["environment"] != c.Environment) {
				return team.ErrDenied
			}
		}
		if decoder.Decode(new(any)) != io.EOF {
			return impactStale
		}
		if first == "" {
			first = events[0].TS
		}
		end := events[len(events)-1]
		last = end.TS
		at, err := time.Parse(time.RFC3339Nano, last)
		if err != nil || serviceStamp(at)+end.ID != page.cursor {
			return impactStale
		}
		return cmp.Add(events)
	}
	if c.Service == "" {
		err = s.readImpactPages(ctx, c, ceiling, from, to, consume)
	} else {
		// Fetch at most one more minimized service page while evaluating
		// this one. QueryRow.Scan releases SQLite before the unbuffered
		// handoff. Both success and early failure wait for the reader.
		readCtx, cancel := context.WithCancel(ctx)
		pages := make(chan impactPage)
		done := make(chan error, 1)
		go func() {
			done <- s.readImpactPages(readCtx, c, ceiling, from, to, func(page impactPage) error {
				select {
				case pages <- page:
					return nil
				case <-readCtx.Done():
					return readCtx.Err()
				}
			})
			close(pages)
		}()
		for page := range pages {
			if err = consume(page); err != nil {
				break
			}
		}
		cancel()
		if readErr := <-done; err == nil {
			err = readErr
		}
	}
	if err != nil {
		return ruleimpact.Report{}, err
	}
	report, err := cmp.Finish()
	if err == nil && report.Total > 0 {
		if report.From == "" {
			report.From = first
		}
		if report.To == "" {
			report.To = last
		}
	}
	return report, err
}
