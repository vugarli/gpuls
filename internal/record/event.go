// Package record defines what a run writes and how it is encoded.
package record

// Event is a report as it leaves the device.
type Event struct {
	ID       string
	Seq      uint64
	TimeMs   int64 // fix time by the device's clock, Unix milliseconds
	Lat, Lon float64
	Speed    float64  // m/s
	Heading  float64  // degrees clockwise from north, 0 to 360
	Faults   FaultSet // only set if they are to be shown
}

// Truth is where a device really was at a report, before noise and faults.
type Truth struct {
	Event   // TimeMs is the true virtual time
	Stopped bool
}

// Encoder writes events in one format. Workers share it, so it must not keep
// state. It must also be comparable: sinks with equal encoders share one encoding.
type Encoder interface {
	AppendEvent(dst []byte, e *Event) []byte
}
