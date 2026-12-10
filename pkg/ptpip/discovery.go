package ptpip

import "context"

// CameraEndpoint represents a discovered or manually configured PTP/IP camera endpoint.
type CameraEndpoint struct {
	IP   string
	Port int
	Name string
}

// Discoverer defines the interface for automatic camera discovery (e.g. SSDP/UPnP) in future milestones.
type Discoverer interface {
	Discover(ctx context.Context) ([]CameraEndpoint, error)
}
