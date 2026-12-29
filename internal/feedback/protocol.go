// Package feedback implements Cache Feedback Protocol v1 snapshots, the
// optional asynchronous EmbyBond feedback sender, device identity persistence
// and the client side of the optional pairing handshake.
//
// EBCache remains fully functional when no EmbyBond endpoint is configured or
// when every feedback request fails. This package never blocks cache I/O.
package feedback

// ProtocolVersion is the Cache Feedback Protocol version implemented here.
const ProtocolVersion = 1

// RequiredProtocolRange is shown in diagnostics and release notes.
const SupportedProtocolRange = "1"

// Snapshot is the exact Cache Feedback Protocol v1 JSON payload posted to
// POST /__embybond/cache-feedback/v1. Fields intentionally use the protocol's
// snake_case names and units (bytes, Mbps, milliseconds).
//
// estimated_bitrate_mbps, playback_rate and paused are pointers without
// omitempty: when the proxy cannot determine them honestly they must be
// encoded as JSON null, never fabricated.
type Snapshot struct {
	ProtocolVersion           int      `json:"protocol_version"`
	DeviceID                  string   `json:"device_id"`
	SessionID                 string   `json:"session_id"`
	MediaSessionID            string   `json:"media_session_id"`
	Seq                       uint64   `json:"seq"`
	ContiguousForwardBytes    int64    `json:"contiguous_forward_bytes"`
	CacheCapacityBytes        int64    `json:"cache_capacity_bytes"`
	ForwardHighWatermarkBytes int64    `json:"forward_high_watermark_bytes"`
	ForwardLowWatermarkBytes  int64    `json:"forward_low_watermark_bytes"`
	EstimatedBitrateMbps      *float64 `json:"estimated_bitrate_mbps"`
	PlaybackRate              *float64 `json:"playback_rate"`
	PlaybackActive            bool     `json:"playback_active"`
	Paused                    *bool    `json:"paused"`
	CacheState                string   `json:"cache_state"`
	StarvationCount           int64    `json:"starvation_count"`
	StarvationDurationMs      int64    `json:"starvation_duration_ms"`
	ReconnectCount            int64    `json:"reconnect_count"`
	UpdatedAt                 int64    `json:"updated_at"`
}
