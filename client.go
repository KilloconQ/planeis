package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds connection settings for a self-hosted Plane instance.
// File values are overridden by PLANE_BASE_URL / PLANE_WORKSPACE / PLANE_API_KEY env vars.
type Config struct {
	BaseURL   string `json:"base_url"`
	Workspace string `json:"workspace"`
	APIKey    string `json:"api_key"`
}

func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "planeis", "config.json"), nil
}

func loadConfig() (Config, error) {
	var cfg Config
	if p, err := configPath(); err == nil {
		data, err := os.ReadFile(p)
		switch {
		case err == nil:
			if err := json.Unmarshal(data, &cfg); err != nil {
				return cfg, fmt.Errorf("invalid config %s: %w", p, err)
			}
		case !errors.Is(err, fs.ErrNotExist):
			return cfg, err
		}
	}
	if v := os.Getenv("PLANE_BASE_URL"); v != "" {
		cfg.BaseURL = v
	}
	if v := os.Getenv("PLANE_WORKSPACE"); v != "" {
		cfg.Workspace = v
	}
	if v := os.Getenv("PLANE_API_KEY"); v != "" {
		cfg.APIKey = v
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return cfg, nil
}

func saveConfig(cfg Config) error {
	p, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	// This file holds an API key. CreateTemp makes it 0600, and the rename
	// replaces any older file together with its looser permissions.
	tmp, err := os.CreateTemp(filepath.Dir(p), "config-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// APIError is returned for any non-2xx response from Plane.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("plane api error: status %d: %s", e.Status, e.Body)
}

type Client struct {
	cfg   Config
	http  *http.Client
	sleep func(time.Duration)
}

const maxRetries = 2

// retryDelay reads how long Plane asks us to wait, capped at its 1 minute window.
func retryDelay(h http.Header) time.Duration {
	wait := time.Minute
	if s, err := strconv.Atoi(h.Get("Retry-After")); err == nil {
		wait = time.Duration(s) * time.Second
	} else if reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		wait = time.Until(time.Unix(reset, 0))
	}
	return min(max(wait, time.Second), time.Minute)
}

func newClient(cfg Config) *Client {
	return &Client{cfg: cfg, http: &http.Client{Timeout: 30 * time.Second, CheckRedirect: sameOrigin}, sleep: time.Sleep}
}

// sameOrigin refuses redirects that leave the configured scheme and host: Go
// forwards custom headers such as X-API-Key to wherever it is redirected.
func sameOrigin(req *http.Request, via []*http.Request) error {
	first := via[0].URL
	if req.URL.Scheme != first.Scheme || req.URL.Host != first.Host {
		return fmt.Errorf("refusing redirect to %s://%s: check --base-url", req.URL.Scheme, req.URL.Host)
	}
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return nil
}

// do issues an authenticated request against the workspace-scoped API.
// path must start with "/", e.g. "/projects/". body/out may be nil.
func (c *Client) do(method, path string, body any, out any) error {
	if c.cfg.BaseURL == "" || c.cfg.Workspace == "" || c.cfg.APIKey == "" {
		return fmt.Errorf("not authenticated — run: planeis auth login --base-url <url> --workspace <slug> --api-key <key>")
	}
	url := fmt.Sprintf("%s/api/v1/workspaces/%s%s", c.cfg.BaseURL, c.cfg.Workspace, path)

	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = b
	}

	var resp *http.Response
	var respBody []byte
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequest(method, url, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("X-API-Key", c.cfg.APIKey)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err = c.http.Do(req)
		if err != nil {
			return err
		}
		respBody, err = io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return err
		}
		// A 429 was rejected before doing anything, so writes are safe to retry.
		if resp.StatusCode != http.StatusTooManyRequests || attempt == maxRetries {
			break
		}
		wait := retryDelay(resp.Header)
		fmt.Fprintf(os.Stderr, "rate limited, retrying in %s\n", wait)
		c.sleep(wait)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{Status: resp.StatusCode, Body: string(respBody)}
	}

	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			if method != http.MethodGet {
				return fmt.Errorf("%s succeeded but its response could not be read, do not retry: %w", method, err)
			}
			return fmt.Errorf("decoding response: %w (body: %.500s)", err, respBody)
		}
	}
	return nil
}
