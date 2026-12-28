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
