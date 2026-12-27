package record

import (
	"math"
	"strconv"
	"time"
)

// JSON encodes records as JSON Lines, with fixed field order and precision.
type JSON struct{}

// AppendEvent does not escape the ID: device names only use letters, digits, - and _.
func (JSON) AppendEvent(dst []byte, e *Event) []byte {
	dst = appendFix(dst, e)
	if e.Faults != 0 {
		dst = appendFaults(dst, e.Faults)
	}
	return append(dst, "}\n"...)
}

func (JSON) AppendTruth(dst []byte, t *Truth) []byte {
	dst = appendFix(dst, &t.Event)
	if t.Stopped {
		return append(dst, `,"mode":"stopped"}`+"\n"...)
	}
	return append(dst, `,"mode":"moving"}`+"\n"...)
}

// appendFix writes the fields that events and truth share, without the closing brace.
func appendFix(dst []byte, e *Event) []byte {
	dst = append(dst, `{"id":"`...)
	dst = append(dst, e.ID...)
	dst = append(dst, `","seq":`...)
	dst = strconv.AppendUint(dst, e.Seq, 10)
	dst = append(dst, `,"ts":"`...)
	dst = appendTime(dst, e.TimeMs)
	dst = append(dst, `","lat":`...)
	dst = appendFixed(dst, e.Lat, 7)
	dst = append(dst, `,"lon":`...)
	dst = appendFixed(dst, e.Lon, 7)
	dst = append(dst, `,"speed":`...)
	dst = appendFixed(dst, e.Speed, 2)
	dst = append(dst, `,"heading":`...)
	return appendHeading(dst, e.Heading)
}

// 359.96 rounds to 360.0, which is written as 0.0.
func appendHeading(dst []byte, h float64) []byte {
	n := int64(math.Round(h * 10))
	if n >= 3600 {
		n -= 3600
	}
	return appendScaled(dst, n, 1)
}

var pow10 = [...]float64{1, 1e1, 1e2, 1e3, 1e4, 1e5, 1e6, 1e7}

// appendFixed writes v with exactly digits decimals, 1 to 7. Going through an
// integer is several times faster than strconv.AppendFloat.
func appendFixed(dst []byte, v float64, digits int) []byte {
	return appendScaled(dst, int64(math.Round(v*pow10[digits])), digits)
}

func appendScaled(dst []byte, n int64, digits int) []byte {
	if n < 0 {
		dst = append(dst, '-')
		n = -n
	}
	var buf [24]byte
	i := len(buf)
	for range digits {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	i--
	buf[i] = '.'
	for {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
		if n == 0 {
			return append(dst, buf[i:]...)
		}
	}
}

// appendTime writes RFC 3339 in UTC with milliseconds.
func appendTime(dst []byte, ms int64) []byte {
	t := time.UnixMilli(ms).UTC()
	year, month, day := t.Date()
	hour, minute, sec := t.Clock()
	dst = appendInt(dst, year, 4)
	dst = append(dst, '-')
	dst = appendInt(dst, int(month), 2)
	dst = append(dst, '-')
	dst = appendInt(dst, day, 2)
	dst = append(dst, 'T')
	dst = appendInt(dst, hour, 2)
	dst = append(dst, ':')
	dst = appendInt(dst, minute, 2)
	dst = append(dst, ':')
	dst = appendInt(dst, sec, 2)
	dst = append(dst, '.')
	dst = appendInt(dst, t.Nanosecond()/int(time.Millisecond), 3)
	return append(dst, 'Z')
}

// appendInt writes n zero-padded to width digits, at most 4.
func appendInt(dst []byte, n, width int) []byte {
	var buf [4]byte
	for i := width - 1; i >= 0; i-- {
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return append(dst, buf[:width]...)
}
