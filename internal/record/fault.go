package record

import "strconv"

// FaultType is a kind of fault, see specs/faults.md. The order is the one that
// the fault log and show-faults use.
type FaultType uint8

const (
	Dropout FaultType = iota
	Fatal
	StoreForward
	Jump
	Drift
	Frozen
	Skew
	Duplicate
	Reorder
	NullIsland

	FaultTypes = iota // how many there are
)

var faultNames = [FaultTypes]string{"dropout", "fatal", "store-forward", "jump", "drift",
	"frozen", "skew", "duplicate", "reorder", "null-island"}

// String returns the key used in scenario files and in the output.
func (t FaultType) String() string { return faultNames[t] }

// FaultSet is a set of fault types.
type FaultSet uint16

func (s *FaultSet) Add(t FaultType)     { *s |= 1 << t }
func (s FaultSet) Has(t FaultType) bool { return s&(1<<t) != 0 }

// Fault is one entry of the fault log.
type Fault struct {
	ID                string
	Type              FaultType
	FirstSeq, LastSeq uint64 // the reports it covers
	StartMs           int64  // true virtual time, Unix milliseconds

	// Drawn values and losses. Only those of the fault's own type are written.
	Distance, Bearing float64 // Jump: metres, and degrees clockwise from north
	OffsetMs          int64   // Skew
	Delay             int     // Reorder: reports
	Lost              int     // StoreForward, Reorder: held events that were never sent
}

func (JSON) AppendFault(dst []byte, f *Fault) []byte {
	dst = append(dst, `{"id":"`...)
	dst = append(dst, f.ID...)
	dst = append(dst, `","type":"`...)
	dst = append(dst, f.Type.String()...)
	dst = append(dst, `","first_seq":`...)
	dst = strconv.AppendUint(dst, f.FirstSeq, 10)
	dst = append(dst, `,"last_seq":`...)
	dst = strconv.AppendUint(dst, f.LastSeq, 10)
	dst = append(dst, `,"start":"`...)
	dst = appendTime(dst, f.StartMs)
	dst = append(dst, `","detail":{`...)
	switch f.Type {
	case Jump:
		dst = append(dst, `"distance":`...)
		dst = appendFixed(dst, f.Distance, 1)
		dst = append(dst, `,"bearing":`...)
		dst = appendHeading(dst, f.Bearing)
	case Skew:
		dst = append(dst, `"offset_ms":`...)
		dst = strconv.AppendInt(dst, f.OffsetMs, 10)
	case Reorder:
		dst = append(dst, `"delay":`...)
		dst = strconv.AppendInt(dst, int64(f.Delay), 10)
		dst = append(dst, `,"lost":`...)
		dst = strconv.AppendInt(dst, int64(f.Lost), 10)
	case StoreForward:
		dst = append(dst, `"lost":`...)
		dst = strconv.AppendInt(dst, int64(f.Lost), 10)
	}
	return append(dst, "}}\n"...)
}

// appendFaults writes the last field of an event, for show-faults.
func appendFaults(dst []byte, s FaultSet) []byte {
	sep := `,"faults":["`
	for t := range FaultType(FaultTypes) {
		if s.Has(t) {
			dst = append(dst, sep...)
			dst = append(dst, t.String()...)
			sep = `","`
		}
	}
	return append(dst, `"]`...)
}
