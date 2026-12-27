// Package servicegateway defines the sole control channel from Blue SOC to
// the optional lab executor. The console never runs nginx or supplies a target,
// command, file, host, route, profile, or configuration fragment.
package servicegateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"

	"bluesoc/internal/privatefs"
)

const (
	Profile        = "shop-login-1rps-v1"
	Route          = "/api/login"
	DefaultSeconds = 600
	Observe        = "observe"
	Active         = "active"
	Conflict       = "conflict"
	Unconfirmed    = "unconfirmed"
	MaxFrame       = 4096
	Socket         = "control.sock"
)

var (
	ErrConflict    = errors.New("gateway policy conflict")
	ErrInvalid     = errors.New("invalid gateway request")
	ErrUnconfirmed = errors.New("gateway outcome unconfirmed")
)

// Request always refers to the preconfigured shop login profile.
type Request struct {
	OperationID     string `json:"operation_id"`
	ExpectedVersion string `json:"expected_version,omitempty"`
	DurationSeconds int    `json:"duration_seconds,omitempty"`
}

// Controls are the most recent transition probes, separate from traffic
// statistics. A zero status means that a response was not observed.
type Controls struct {
	Login         int    `json:"login"`
	Decision      string `json:"decision"`
	Orders        int    `json:"orders"`
	Second        int    `json:"second"`
	SecondVersion string `json:"second_version"`
}

// State retains the operation and its original deadline after an explicit
// rollback or automatic expiry. Verified describes this read of the gateway.
type State struct {
	Mode           string    `json:"mode"`
	Version        string    `json:"version"`
	OperationID    string    `json:"operation_id,omitempty"`
	Verified       bool      `json:"verified"`
	StartedAt      time.Time `json:"started_at,omitzero"`
	ExpiresAt      time.Time `json:"expires_at,omitzero"`
	EndedAt        time.Time `json:"ended_at,omitzero"`
	LastVerifiedAt time.Time `json:"last_verified_at,omitzero"`
	EndReason      string    `json:"end_reason,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	Controls       Controls  `json:"controls"`
}

// Command and Reply are one canonical JSON line each on a private socket.
type Command struct {
	Action  string  `json:"action"`
	Request Request `json:"request"`
}

type Reply struct {
	State State  `json:"state"`
	Error string `json:"error,omitempty"`
}

type Client struct{ socket string }

func NewClient(socket string) *Client { return &Client{socket: socket} }

func (c *Client) Status(ctx context.Context) (State, error) {
	return c.call(ctx, Command{Action: "status"})
}

func (c *Client) Apply(ctx context.Context, req Request) (State, error) {
	return c.call(ctx, Command{Action: "apply", Request: req})
}

func (c *Client) Rollback(ctx context.Context, operationID string) (State, error) {
	return c.call(ctx, Command{Action: "rollback", Request: Request{OperationID: operationID}})
}

// One bounded request, no retry. After an interrupted write the caller
// reconciles the operation ID with Status before deciding how to proceed.
func (c *Client) call(ctx context.Context, cmd Command) (State, error) {
	unknown := State{Mode: Unconfirmed, Reason: "gateway_unreachable"}
	if c == nil || !filepath.IsAbs(c.socket) || privatefs.CheckDir(filepath.Dir(c.socket)) != nil {
		return unknown, ErrUnconfirmed
	}
	info, err := os.Lstat(c.socket)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm()&0077 != 0 {
		return unknown, ErrUnconfirmed
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", c.socket)
	if err != nil {
		return unknown, ErrUnconfirmed
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return unknown, ErrUnconfirmed
	}
	data, err := json.Marshal(cmd)
	if err != nil || len(data) >= MaxFrame {
		return unknown, ErrInvalid
	}
	if _, err := conn.Write(append(data, '\n')); err != nil {
		return unknown, ErrUnconfirmed
	}
	line, err := bufio.NewReaderSize(conn, MaxFrame).ReadSlice('\n')
	var reply Reply
	if err != nil || json.Unmarshal(line, &reply) != nil {
		return unknown, ErrUnconfirmed
	}
	canonical, err := json.Marshal(reply)
	if err != nil || !bytes.Equal(canonical, line[:len(line)-1]) {
		return unknown, ErrUnconfirmed
	}
	switch reply.Error {
	case "":
		switch reply.State.Mode {
		case Observe, Active:
			if reply.State.Verified && reply.State.Version != "" {
				return reply.State, nil
			}
		case Conflict, Unconfirmed:
			if cmd.Action == "status" && !reply.State.Verified {
				return reply.State, nil
			}
		}
		return unknown, ErrUnconfirmed
	case "conflict":
		return reply.State, ErrConflict
	case "invalid":
		return reply.State, ErrInvalid
	case "unconfirmed":
		return reply.State, ErrUnconfirmed
	default:
		return unknown, ErrUnconfirmed
	}
}
