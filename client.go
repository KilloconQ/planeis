package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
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
		if data, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(data, &cfg)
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
	// 0600: this file holds an API key.
	return os.WriteFile(p, data, 0600)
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
	cfg  Config
	http *http.Client
}

func newClient(cfg Config) *Client {
	return &Client{cfg: cfg, http: &http.Client{Timeout: 30 * time.Second}}
}

// do issues an authenticated request against the workspace-scoped API.
// path must start with "/", e.g. "/projects/". body/out may be nil.
func (c *Client) do(method, path string, body any, out any) error {
	if c.cfg.BaseURL == "" || c.cfg.Workspace == "" || c.cfg.APIKey == "" {
		return fmt.Errorf("not authenticated — run: planeis auth login --base-url <url> --workspace <slug> --api-key <key>")
	}
	url := fmt.Sprintf("%s/api/v1/workspaces/%s%s", c.cfg.BaseURL, c.cfg.Workspace, path)

	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reqBody = bytes.NewReader(b)
	}

	req, err := http.NewRequest(method, url, reqBody)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", c.cfg.APIKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{Status: resp.StatusCode, Body: string(respBody)}
	}

	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("decoding response: %w (body: %s)", err, string(respBody))
		}
	}
	return nil
}
