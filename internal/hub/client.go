package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/oversire/arbor/internal/home"
)

// Client is the CLI side of the hub.
type Client struct {
	home          home.Home
	http          *http.Client
	log           *slog.Logger
	infoWait      time.Duration
	healthTimeout time.Duration
	answerWait    time.Duration
	stopWait      time.Duration
	poll          time.Duration
}

// CallError is an error answer of the hub.
type CallError struct {
	Status  int
	Code    string
	Message string
}

func (e *CallError) Error() string {
	if e.Code == "" {
		return e.Message
	}
	return e.Code + ": " + e.Message
}

const (
	defaultInfoWait      = 5 * time.Second
	defaultHealthTimeout = time.Second
	defaultAnswerWait    = 2 * time.Second
	defaultStopWait      = 10 * time.Second
	defaultPoll          = 25 * time.Millisecond
)

// ErrNoHub says that no hub runs.
var ErrNoHub = errors.New("no hub runs")

// ErrNoAnswer says that the hub does not answer.
var ErrNoAnswer = errors.New("the hub does not answer")

// NewClient makes the client of the hub of an Arbor folder.
func NewClient(h home.Home) *Client {
	return &Client{
		home: h, http: &http.Client{}, log: slog.Default().With("source", "hub"),
		infoWait: defaultInfoWait, healthTimeout: defaultHealthTimeout,
		answerWait: defaultAnswerWait, stopWait: defaultStopWait, poll: defaultPoll,
	}
}

// Find gives the server.json of the running hub. It waits for the file when a hub holds the lock.
func (c *Client) Find(ctx context.Context) (home.ServerInfo, error) {
	locked, err := c.home.ServerLocked()
	if err != nil {
		return home.ServerInfo{}, err
	}
	if !locked {
		return home.ServerInfo{}, ErrNoHub
	}
	deadline := time.Now().Add(c.infoWait)
	for {
		info, err := c.home.ReadServerInfo()
		if err == nil {
			return info, nil
		}
		if !errors.Is(err, home.ErrNoServer) {
			return home.ServerInfo{}, err
		}
		if !time.Now().Before(deadline) {
			return home.ServerInfo{}, ErrNoAnswer
		}
		select {
		case <-ctx.Done():
			return home.ServerInfo{}, ctx.Err()
		case <-time.After(c.poll):
		}
	}
}

// Health gives GET /v1/health of the hub. It has a limit of 1 second.
func (c *Client) Health(ctx context.Context, info home.ServerInfo) (Health, error) {
	cctx, cancel := context.WithTimeout(ctx, c.healthTimeout)
	defer cancel()
	var h Health
	if err := c.Call(cctx, info, http.MethodGet, "/v1/health", nil, &h); err != nil {
		return Health{}, fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	return h, nil
}

// Call sends one request to the hub. A GET puts in (url.Values) in the query, a POST in the JSON body.
func (c *Client) Call(ctx context.Context, info home.ServerInfo, method, path string, in, out any) error {
	target := fmt.Sprintf("http://127.0.0.1:%d%s", info.Port, path)
	if values, ok := in.(url.Values); ok && method == http.MethodGet && len(values) > 0 {
		target += "?" + values.Encode()
	}
	req, err := hubRequest(ctx, info, method, target, in)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("%w: read answer: %w", ErrNoAnswer, err)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return callError(resp.StatusCode, data)
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode answer: %w", err)
		}
	}
	return nil
}

func hubRequest(ctx context.Context, info home.ServerInfo, method, target string, in any) (*http.Request, error) {
	var body io.Reader
	if method != http.MethodGet && in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, fmt.Errorf("make request: %w", err)
	}
	if method != http.MethodGet && in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if info.Token != "" {
		req.Header.Set("X-Arbor-Token", info.Token)
	}
	return req, nil
}

func callError(status int, data []byte) error {
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &envelope) == nil && envelope.Error.Code != "" {
		return &CallError{Status: status, Code: envelope.Error.Code, Message: envelope.Error.Message}
	}
	return &CallError{Status: status, Code: "internal", Message: strings.TrimSpace(string(data))}
}

// Status gives the state of the hub. It implements ops.HubState in the CLI.
func (c *Client) Status(ctx context.Context) (Status, error) {
	st := Status{Running: false, LockFile: c.home.ServerLock(), LogFile: c.home.ServerLog()}
	locked, err := c.home.ServerLocked()
	if err != nil {
		return st, err
	}
	if !locked {
		if info, err := c.home.ReadServerInfo(); err == nil {
			st.StalePID = info.PID
		}
		return st, nil
	}
	info, err := c.Find(ctx)
	if err != nil {
		return st, err
	}
	var got Status
	if err := c.Call(ctx, info, http.MethodGet, "/v1/server", nil, &got); err != nil {
		return st, err
	}
	if got.LockFile == "" {
		got.LockFile = st.LockFile
	}
	if got.LogFile == "" {
		got.LogFile = st.LogFile
	}
	if got.Workspaces == nil {
		got.Workspaces = []WorkerInfo{}
	}
	return got, nil
}

// Stop stops the hub. It implements the Stop of ops.HubState in the CLI.
func (c *Client) Stop(ctx context.Context) (Stopped, error) {
	info, err := c.Find(ctx)
	if err != nil {
		return Stopped{}, err
	}
	if owner := info.OwnedBy(); owner != "arbor" {
		return Stopped{}, &OtherOwner{PID: info.PID, Owner: owner}
	}
	callCtx, cancel := context.WithTimeout(ctx, c.answerWait)
	var out Stopped
	err = c.Call(callCtx, info, http.MethodPost, "/v1/server/stop", nil, &out)
	cancel()
	if err != nil {
		var ce *CallError
		if errors.As(err, &ce) {
			return Stopped{}, err
		}
		if !errors.Is(err, ErrNoAnswer) {
			return Stopped{}, err
		}
		return c.signalStop(ctx, info)
	}
	freed, err := c.waitUnlocked(ctx, c.stopWait)
	if err != nil {
		return Stopped{}, err
	}
	if !freed {
		return Stopped{}, fmt.Errorf("%w: the hub does not stop", ErrNoAnswer)
	}
	return out, nil
}

func (c *Client) signalStop(ctx context.Context, info home.ServerInfo) (Stopped, error) {
	locked, err := c.home.ServerLocked()
	if err != nil {
		return Stopped{}, err
	}
	if !locked {
		return Stopped{PID: info.PID}, nil
	}
	lockPID, err := c.home.ServerLockPID()
	if err != nil {
		return Stopped{}, err
	}
	if lockPID == 0 || lockPID != info.PID {
		return Stopped{}, fmt.Errorf("%w: the pid of server.lock does not match server.json", ErrNoAnswer)
	}
	if err := syscall.Kill(lockPID, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return Stopped{}, fmt.Errorf("signal %d: %w", lockPID, err)
	}
	freed, err := c.waitUnlocked(ctx, c.stopWait)
	if err != nil {
		return Stopped{}, err
	}
	if freed {
		return Stopped{PID: lockPID}, nil
	}
	if err := syscall.Kill(lockPID, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return Stopped{}, fmt.Errorf("kill %d: %w", lockPID, err)
	}
	freed, err = c.waitUnlocked(ctx, c.stopWait)
	if err != nil {
		return Stopped{}, err
	}
	if freed {
		return Stopped{PID: lockPID}, nil
	}
	return Stopped{}, fmt.Errorf("%w: pid %d does not stop", ErrNoAnswer, lockPID)
}

func (c *Client) waitUnlocked(ctx context.Context, limit time.Duration) (bool, error) {
	deadline := time.Now().Add(limit)
	for {
		locked, err := c.home.ServerLocked()
		if err != nil {
			return false, err
		}
		if !locked {
			return true, nil
		}
		if !time.Now().Before(deadline) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(c.poll):
		}
	}
}
