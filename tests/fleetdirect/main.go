// This dashboard client runs only inside the disposable receiver container.
// It cannot dial a non-loopback service. Grants leave through a private pipe.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

const (
	origin    = "http://127.0.0.1:18123"
	workspace = "fleet-direct"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if os.Geteuid() == 0 || len(args) == 0 {
		return errors.New("use the unprivileged Fleet test runner")
	}
	method, path := "GET", args[0]
	var payload []byte
	switch path {
	case "init":
		b := make([]byte, 32)
		rand.Read(b)
		token := []byte(hex.EncodeToString(b))
		policy, _ := json.Marshal([]map[string]any{{
			"id": "lab-admin", "role": "admin", "token_sha256": fmt.Sprintf("%x", sha256.Sum256(token)),
			"workspaces": []string{workspace},
		}})
		if err := os.WriteFile("/tmp/operator", token, 0600); err != nil {
			return err
		}
		return os.WriteFile("/tmp/policy.json", policy, 0600)
	case "fleet", "events", "state":
	case "grants":
		if len(args) != 3 || (args[2] != "minimal" && args[2] != "custom") {
			return errors.New("expected an alias and a test profile")
		}
		method, path = "POST", "fleet/grants"
		payload, _ = json.Marshal(map[string]string{
			"alias": args[1], "os": "linux", "arch": "arm64", "profile": args[2],
		})
	case "revoke":
		if len(args) != 2 {
			return errors.New("missing device argument")
		}
		method, path = "POST", "fleet/revoke"
		payload, _ = json.Marshal(map[string]string{"id": args[1]})
	case "investigate":
		method, path = "POST", "automation"
		payload = []byte(`{"mode":"investigate"}`)
	case "journal":
		if len(args) != 2 {
			return errors.New("missing case argument")
		}
		path = "analyst?case=" + url.QueryEscape(args[1])
	default:
		return errors.New("unsupported test operation")
	}
	token, err := os.ReadFile("/tmp/operator")
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, origin+"/api/v1/"+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("X-Workspace", workspace)
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+string(token))
	c := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("dashboard request failed with status %d", res.StatusCode)
	}
	_, err = io.Copy(os.Stdout, io.LimitReader(res.Body, 2<<20))
	return err
}
