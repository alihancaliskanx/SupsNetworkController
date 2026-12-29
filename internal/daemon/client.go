package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

func NewClient(addr string) *Client {
	if addr == "" {
		addr = DefaultControlAddr
	}
	return &Client{
		BaseURL: "http://" + addr,
		HTTP:    &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *Client) Ping() bool {
	hc := &http.Client{Timeout: 300 * time.Millisecond}
	resp, err := hc.Get(c.BaseURL + "/health")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (c *Client) Status() (*StatusReport, error) {
	resp, err := c.HTTP.Get(c.BaseURL + "/status")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var st StatusReport
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return nil, err
	}
	return &st, nil
}

func (c *Client) Post(path string, payload any) (ActionResponse, error) {
	var body bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&body).Encode(payload); err != nil {
			return ActionResponse{}, err
		}
	}
	resp, err := c.HTTP.Post(c.BaseURL+path, "application/json", &body)
	if err != nil {
		return ActionResponse{}, err
	}
	defer resp.Body.Close()
	var out ActionResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return ActionResponse{}, fmt.Errorf("invalid service response: %w", err)
	}
	return out, nil
}
