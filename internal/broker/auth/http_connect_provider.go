package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	packets "github.com/BAN1ce/skyTree/pkg/mqtt5"
)

type connectHTTPRequest struct {
	ClientID string `json:"client_id"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type connectHTTPResponse struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
}

// HTTPConnectProvider validates CONNECT credentials via HTTP.
type HTTPConnectProvider struct {
	endpoint string
	timeout  int
	client   *http.Client
}

func NewHTTPConnectProvider(endpoint string, timeoutSeconds int) *HTTPConnectProvider {
	validTimeout := ValidateTimeout(timeoutSeconds)
	timeout := validTimeout
	return &HTTPConnectProvider{
		endpoint: endpoint,
		timeout:  timeout,
		client: &http.Client{
			Timeout: timeoutDuration(validTimeout),
		},
	}
}

func (p *HTTPConnectProvider) AuthenticateConnect(ctx context.Context, clientID string, connect *packets.Connect) error {
	if p == nil || connect == nil {
		return errAuthenticationFailed
	}
	if !connect.UsernameFlag || !connect.PasswordFlag {
		return errAuthenticationFailed
	}
	body, err := json.Marshal(connectHTTPRequest{
		ClientID: clientID,
		Username: string(connect.Username),
		Password: string(connect.Password),
	})
	if err != nil {
		return fmt.Errorf("marshal connect auth request: %w", err)
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeoutDuration(p.timeout))
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create connect auth request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("connect auth http request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read connect auth response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return errAuthenticationFailed
	}
	var parsed connectHTTPResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("parse connect auth response: %w", err)
	}
	if !parsed.Allowed {
		return errAuthenticationFailed
	}
	return nil
}

func timeoutDuration(seconds int) time.Duration {
	return time.Duration(seconds) * time.Second
}
