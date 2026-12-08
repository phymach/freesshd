// Package service runs freeSSHd as a Windows service and installs,
// removes, starts and stops it. On other platforms every operation returns
// ErrUnsupported.
package service

// Name is the service name and display name (same as the original).
const Name = "FreeSSHDService"
