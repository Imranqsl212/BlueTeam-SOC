package main

import (
	"bluesoc/internal/privatefs"
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"bluesoc/internal/access"
	"bluesoc/internal/app"
	_ "github.com/lib/pq"
)

type profiles struct {
	profile, directory, user, database string
	port                               int
	endpoint, model, workspace         string
	serviceSelector                    bool
}

func (p *profiles) flags(f *flag.FlagSet) {
	f.StringVar(&p.profile, "profile", "lite", "serve profile, lite or team")
	f.StringVar(&p.directory, "pg-socket", "", "Team PostgreSQL private socket directory")
	f.IntVar(&p.port, "pg-port", 15437, "PostgreSQL Unix socket port")
	f.StringVar(&p.user, "pg-user", "bluesoc", "Team PostgreSQL user")
	f.StringVar(&p.database, "pg-database", "bluesoc", "Team PostgreSQL database")
	f.StringVar(&p.endpoint, "ollama", "", "optional Ollama origin at http://127.0.0.1:PORT")
	f.StringVar(&p.model, "model", "", "approved model tag for local selection")
	f.BoolVar(&p.serviceSelector, "service-model-only", false, "limit local inference to service case focus selection")
	f.StringVar(&p.workspace, "model-workspace", "", "explicit workspace for local inference")
}
func (p profiles) validate(cmd string, policy *access.Policy) error {
	if p.profile != "lite" && p.profile != "team" {
		return errors.New("profile must be lite or team")
	}
	if p.profile == "team" {
		if (cmd != "serve" && cmd != "team-checkpoint") || policy == nil || p.directory == "" {
			return errors.New("Team requires serve or team-checkpoint, -access and -pg-socket")
		}
		if err := policy.EachGrant(func(string, string, string) {}); err != nil {
			return err
		}
	} else if p.directory != "" {
		return errors.New("-pg-socket requires -profile team")
	}
	if p.serviceSelector || p.endpoint != "" || p.model != "" || p.workspace != "" {
		if cmd != "serve" || p.endpoint == "" || p.model == "" || p.workspace == "" {
			return errors.New("for local inference specify -ollama, -model and -model-workspace together on serve")
		}
	}
	return nil
}

func (p profiles) connect(ctx context.Context, s *app.Store, policy *access.Policy) (*sql.DB, error) {
	if p.serviceSelector {
		if err := s.EnableServiceSelector(p.endpoint, p.model, p.workspace); err != nil {
			return nil, err
		}
	} else if p.endpoint != "" {
		if err := s.EnableInference(ctx, p.endpoint, p.model, p.workspace); err != nil {
			return nil, err
		}
	}
	if p.profile == "lite" {
		return nil, nil
	}
	db, err := p.openPostgres()
	if err != nil {
		return nil, err
	}
	startup, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	if err = s.EnableTeam(startup, db, policy); err != nil {
		db.Close()
		return nil, fmt.Errorf("Team initialization failed: %w", err)
	}
	return db, nil
}

func (p profiles) openPostgres() (*sql.DB, error) {
	socket, err := filepath.Abs(p.directory)
	if err != nil {
		return nil, errors.New("invalid Team socket path")
	}
	if runtime.GOOS == "windows" {
		return nil, errors.New("Team needs a PostgreSQL Unix socket on Linux or macOS")
	}
	if privatefs.CheckDir(socket) != nil {
		return nil, errors.New("Team needs a private PostgreSQL socket directory owned by this account")
	}
	simple := regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)
	if !simple.MatchString(p.database) || !simple.MatchString(p.user) || p.port <= 0 || p.port > 65535 || strings.ContainsAny(socket, "\r\n") {
		return nil, errors.New("invalid Team PostgreSQL options")
	}
	path := strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(socket)
	dsn := fmt.Sprintf("host='%s' port=%d dbname=%s user=%s connect_timeout=3 sslmode=disable application_name=bluesoc_team statement_timeout=8000", path, p.port, p.database, p.user)
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, errors.New("Team database configuration failed")
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	return db, nil
}
