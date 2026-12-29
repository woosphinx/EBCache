// Package ebcachetv is the small gomobile binding surface used by the Android
// TV app. Keeping this wrapper in its own module lets the Go core stay on
// Go 1.23 with zero third-party dependencies while the Android binding module
// carries gomobile/x/mobile as build tooling.
package ebcachetv

import "ebcache/mobile"

// Version returns the EBCache core version embedded in the AAR.
func Version() string { return mobile.Version }

// DefaultConfigJSON returns the default configuration JSON.
func DefaultConfigJSON() string { return mobile.DefaultConfigJSON() }

// Start starts the local proxy service with a JSON config overlay.
func Start(configJSON string) error { return mobile.Start(configJSON) }

// Stop stops the local proxy service and releases cache resources.
func Stop() { mobile.Stop() }

// StatusJSON returns the current status snapshot as JSON.
func StatusJSON() string { return mobile.StatusJSON() }

// SupportedFeedbackProtocols returns the supported feedback protocol range.
func SupportedFeedbackProtocols() string { return mobile.SupportedFeedbackProtocols() }

// NewDeviceID returns a random non-hardware device identifier.
func NewDeviceID() string { return mobile.NewDeviceID() }

// Pair performs the optional EmbyBond pairing handshake and returns JSON with
// token/endpoint/protocol_version. Callers must store token in Android secure
// storage, never in plain SharedPreferences.
func Pair(pairingAddress string, deviceID string, deviceName string, pairingCode string) (string, error) {
	return mobile.Pair(pairingAddress, deviceID, deviceName, pairingCode)
}
