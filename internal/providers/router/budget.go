package router

import "sync"

type BudgetSnapshot struct {
	Cap       uint64 `json:"cap"`
	Committed uint64 `json:"committed"`
	Reserved  uint64 `json:"reserved"`
	Remaining uint64 `json:"remaining"`
}

// Budget enforces one hard cap across concurrent route decisions.
type Budget struct {
	mu           sync.Mutex
	cap          uint64
	committed    uint64
	reserved     uint64
	next         uint64
	reservations map[uint64]uint64
}

func NewBudget(cap uint64) *Budget {
	return &Budget{cap: cap, reservations: map[uint64]uint64{}}
}

func (budget *Budget) Snapshot() BudgetSnapshot {
	if budget == nil {
		return BudgetSnapshot{}
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	return budget.snapshotLocked()
}

func (budget *Budget) snapshotLocked() BudgetSnapshot {
	used := budget.committed + budget.reserved
	return BudgetSnapshot{Cap: budget.cap, Committed: budget.committed, Reserved: budget.reserved, Remaining: budget.cap - used}
}

func (budget *Budget) canReserve(amount uint64) bool {
	if budget == nil {
		return amount == 0
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	return amount <= budget.snapshotLocked().Remaining
}

func (budget *Budget) reserve(amount uint64) (*Reservation, error) {
	if budget == nil {
		if amount == 0 {
			return nil, nil
		}
		return nil, ErrBudgetExceeded
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if amount > budget.snapshotLocked().Remaining {
		return nil, ErrBudgetExceeded
	}
	if budget.reservations == nil {
		budget.reservations = map[uint64]uint64{}
	}
	budget.next++
	id := budget.next
	budget.reservations[id] = amount
	budget.reserved += amount
	return &Reservation{budget: budget, id: id, amount: amount}, nil
}

// Reservation is a single-use budget hold.
type Reservation struct {
	budget *Budget
	id     uint64
	amount uint64
}

func (reservation *Reservation) Amount() uint64 {
	if reservation == nil {
		return 0
	}
	return reservation.amount
}

func (reservation *Reservation) Commit() error {
	return reservation.finish(true)
}

func (reservation *Reservation) Release() error {
	return reservation.finish(false)
}

func (reservation *Reservation) finish(commit bool) error {
	if reservation == nil || reservation.budget == nil {
		return ErrReservationClosed
	}
	budget := reservation.budget
	budget.mu.Lock()
	amount, exists := budget.reservations[reservation.id]
	if !exists {
		budget.mu.Unlock()
		return ErrReservationClosed
	}
	delete(budget.reservations, reservation.id)
	budget.reserved -= amount
	if commit {
		budget.committed += amount
	}
	budget.mu.Unlock()
	return nil
}
