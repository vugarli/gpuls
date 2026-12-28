package record

import (
	"strconv"
	"strings"
)

// Tile38 encodes events as SET commands in the Redis protocol, which put the
// device at its new position in a collection.
type Tile38 struct {
	Key string // of the collection; {group} stands for the device's group
}

func (t Tile38) AppendEvent(dst []byte, e *Event) []byte {
	dst = append(dst, "*18\r\n$3\r\nSET\r\n"...)
	dst = t.appendKey(dst, e.ID)
	dst = appendArg(dst, e.ID)

	var buf [32]byte // the length of a value comes before it
	dst = append(dst, "$5\r\nFIELD\r\n$5\r\nspeed\r\n"...)
	dst = appendArg(dst, appendFixed(buf[:0], e.Speed, 2))
	dst = append(dst, "$5\r\nFIELD\r\n$7\r\nheading\r\n"...)
	dst = appendArg(dst, appendHeading(buf[:0], e.Heading))
	dst = append(dst, "$5\r\nFIELD\r\n$3\r\nseq\r\n"...)
	dst = appendArg(dst, strconv.AppendUint(buf[:0], e.Seq, 10))
	dst = append(dst, "$5\r\nFIELD\r\n$2\r\nts\r\n"...)
	dst = appendArg(dst, strconv.AppendInt(buf[:0], e.TimeMs, 10))
	dst = append(dst, "$5\r\nPOINT\r\n"...)
	dst = appendArg(dst, appendFixed(buf[:0], e.Lat, 7))
	return appendArg(dst, appendFixed(buf[:0], e.Lon, 7))
}

// appendKey takes the group from the device's ID, which is group-number.
func (t Tile38) appendKey(dst []byte, id string) []byte {
	const placeholder = "{group}"
	n := strings.Count(t.Key, placeholder)
	if n == 0 {
		return appendArg(dst, t.Key)
	}
	group := id[:strings.LastIndexByte(id, '-')]
	dst = appendLen(dst, '$', len(t.Key)+n*(len(group)-len(placeholder)))
	rest := t.Key
	for range n {
		before, after, _ := strings.Cut(rest, placeholder)
		dst = append(dst, before...)
		dst = append(dst, group...)
		rest = after
	}
	dst = append(dst, rest...)
	return append(dst, "\r\n"...)
}

// AppendCommand writes any command in the Redis protocol.
func AppendCommand(dst []byte, args ...string) []byte {
	dst = appendLen(dst, '*', len(args))
	for _, a := range args {
		dst = appendArg(dst, a)
	}
	return dst
}

func appendArg[T string | []byte](dst []byte, arg T) []byte {
	dst = appendLen(dst, '$', len(arg))
	dst = append(dst, arg...)
	return append(dst, "\r\n"...)
}

func appendLen(dst []byte, kind byte, n int) []byte {
	dst = append(dst, kind)
	dst = strconv.AppendInt(dst, int64(n), 10)
	return append(dst, "\r\n"...)
}
