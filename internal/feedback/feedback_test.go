package feedback

import (
	"encoding/json"
	"testing"
)

// Verification 4 support: exact protocol v1 wire shape and explicit nulls.
func TestProtocolV1JSONShape(t *testing.T) {
	snap := Snapshot{
		ProtocolVersion:           ProtocolVersion,
		DeviceID:                  "dev-1",
		SessionID:                 "sess-1",
		MediaSessionID:            "media-1",
		Seq:                       7,
		ContiguousForwardBytes:    1048576,
		CacheCapacityBytes:        536870912,
		ForwardHighWatermarkBytes: 480000000,
		ForwardLowWatermarkBytes:  380000000,
		EstimatedBitrateMbps:      nil,
		PlaybackRate:              nil,
		PlaybackActive:            true,
		Paused:                    nil,
		CacheState:                "normal_prefetch",
		StarvationCount:           0,
		StarvationDurationMs:      0,
		ReconnectCount:            0,
		UpdatedAt:                 1790000000000,
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	required := []string{
		"protocol_version", "device_id", "session_id", "media_session_id", "seq",
		"contiguous_forward_bytes", "cache_capacity_bytes",
		"forward_high_watermark_bytes", "forward_low_watermark_bytes",
		"estimated_bitrate_mbps", "playback_rate", "playback_active", "paused",
		"cache_state", "starvation_count", "starvation_duration_ms",
		"reconnect_count", "updated_at",
	}
	if len(m) != len(required) {
		t.Fatalf("field count=%d want %d: %s", len(m), len(required), raw)
	}
	for _, k := range required {
		if _, ok := m[k]; !ok {
			t.Fatalf("missing protocol field %q in %s", k, raw)
		}
	}
	for _, k := range []string{"estimated_bitrate_mbps", "playback_rate", "paused"} {
		if string(m[k]) != "null" {
			t.Fatalf("%s=%s want null", k, m[k])
		}
	}
}
