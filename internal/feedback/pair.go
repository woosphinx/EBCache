package feedback

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// PairEndpoint returns the pairing handshake endpoint under baseURL.
func PairEndpoint(baseURL string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/__embybond/cache-pair/v1"
}

// FeedbackEndpoint returns the protocol v1 feedback endpoint under baseURL.
func FeedbackEndpoint(baseURL string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/__embybond/cache-feedback/v1"
}

// PairRequest is the client request for the optional EmbyBond pairing
// handshake. EmbyBond's authoritative docs/cache-feedback-v1.md was not present
// in the checked-out EmbyBond tree, so this client contract is intentionally
// small and failure is non-fatal for standalone caching.
type PairRequest struct {
	ProtocolVersion int    `json:"protocol_version"`
	DeviceID        string `json:"device_id"`
	DeviceName      string `json:"device_name,omitempty"`
	PairingCode     string `json:"pairing_code,omitempty"`
}

// PairResult is the credential returned by a successful pairing.
type PairResult struct {
	ProtocolVersion int    `json:"protocol_version"`
	Token           string `json:"token"`
	Endpoint        string `json:"endpoint,omitempty"`
}

// ErrPairingUnsupported means the EmbyBond instance has no pairing endpoint
// (for example an older EmbyBond without Cache Feedback Protocol v1).
var ErrPairingUnsupported = errors.New("EmbyBond pairing endpoint is not available")

// Pair performs the optional pairing request against baseURL and returns the
// credential. Redirects are refused so credentials can never be forwarded to
// another origin. Error messages never include response bodies or tokens.
func Pair(ctx context.Context, baseURL, deviceID, deviceName, pairingCode string) (PairResult, error) {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return PairResult{}, errors.New("pairing address is required")
	}
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return PairResult{}, errors.New("pairing address must be http(s)://host[:port]")
	}
	if err := ValidateDeviceID(deviceID); err != nil {
		return PairResult{}, err
	}
	body, err := json.Marshal(PairRequest{
		ProtocolVersion: ProtocolVersion,
		DeviceID:        strings.TrimSpace(deviceID),
		DeviceName:      strings.TrimSpace(deviceName),
		PairingCode:     strings.TrimSpace(pairingCode),
	})
	if err != nil {
		return PairResult{}, errors.New("encode pairing request failed")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   5 * time.Second,
			DisableCompression:    true,
			ResponseHeaderTimeout: 6 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return errors.New("pairing redirect refused")
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, PairEndpoint(baseURL), bytes.NewReader(body))
	if err != nil {
		return PairResult{}, errors.New("invalid pairing address")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "EBCache/"+CoreVersion)
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return PairResult{}, errors.New("pairing request timed out")
		}
		return PairResult{}, errors.New("pairing request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return PairResult{}, ErrPairingUnsupported
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return PairResult{}, fmt.Errorf("pairing failed (HTTP %d)", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if err != nil {
		return PairResult{}, errors.New("pairing response read failed")
	}
	var out PairResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return PairResult{}, errors.New("pairing response is not valid JSON")
	}
	if out.ProtocolVersion != 0 && out.ProtocolVersion != ProtocolVersion {
		return PairResult{}, fmt.Errorf("unsupported pairing protocol version %d", out.ProtocolVersion)
	}
	out.Token = strings.TrimSpace(out.Token)
	if out.Token == "" {
		return PairResult{}, errors.New("pairing response did not include a credential")
	}
	out.ProtocolVersion = ProtocolVersion
	out.Endpoint = strings.TrimSpace(out.Endpoint)
	if out.Endpoint != "" {
		if !strings.HasPrefix(out.Endpoint, "/") || strings.Contains(out.Endpoint, "://") {
			out.Endpoint = ""
		}
	}
	return out, nil
}

// CoreVersion is kept in sync with mobile.Version/CLI for User-Agent strings.
// It is a variable so tests can keep it stable without importing mobile.
var CoreVersion = "0.4.0"
