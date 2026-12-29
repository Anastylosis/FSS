package torrent

import (
	"bytes"
	"errors"
	"strconv"
)

const maxDepth = 32

// Every error is a fixed text: an input byte in one could be part of a passkey.
var (
	errTruncated = errors.New("truncated data")
	errSyntax    = errors.New("malformed bencode")
	errDepth     = errors.New("nested too deeply")
	errRange     = errors.New("number out of range")
	errType      = errors.New("field has the wrong type")
	errDuplicate = errors.New("duplicate key")
)

// decoder is a cursor over bencoded data. Strings it returns alias data.
type decoder struct {
	data  []byte
	pos   int
	depth int
}

func (d *decoder) peek() (byte, error) {
	if d.pos >= len(d.data) {
		return 0, errTruncated
	}
	return d.data[d.pos], nil
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func (d *decoder) isString() bool {
	c, err := d.peek()
	return err == nil && isDigit(c)
}

func (d *decoder) isKind(kind byte) bool {
	c, err := d.peek()
	return err == nil && c == kind
}

func (d *decoder) str() ([]byte, error) {
	c, err := d.peek()
	if err != nil {
		return nil, err
	}
	if !isDigit(c) {
		return nil, errType
	}
	n := 0
	for start := d.pos; ; d.pos++ {
		if c, err = d.peek(); err != nil {
			return nil, err
		}
		if c == ':' {
			break
		}
		if !isDigit(c) || (d.pos > start && n == 0) {
			return nil, errSyntax
		}
		// Bounded by the input size, so n cannot overflow.
		if n = n*10 + int(c-'0'); n > len(d.data) {
			return nil, errTruncated
		}
	}
	d.pos++
	if n > len(d.data)-d.pos {
		return nil, errTruncated
	}
	s := d.data[d.pos : d.pos+n]
	d.pos += n
	return s, nil
}

// digits returns the text of an integer of any size, checked for syntax.
func (d *decoder) digits() ([]byte, error) {
	c, err := d.peek()
	if err != nil {
		return nil, err
	}
	if c != 'i' {
		return nil, errType
	}
	rest := d.data[d.pos+1:]
	end := bytes.IndexByte(rest, 'e')
	if end < 0 {
		return nil, errTruncated
	}
	text := rest[:end]
	abs := bytes.TrimPrefix(text, []byte("-"))
	if len(abs) == 0 || (abs[0] == '0' && len(text) > 1) {
		return nil, errSyntax
	}
	for _, c := range abs {
		if !isDigit(c) {
			return nil, errSyntax
		}
	}
	d.pos += end + 2
	return text, nil
}

func (d *decoder) int() (int64, error) {
	text, err := d.digits()
	if err != nil {
		return 0, err
	}
	if len(text) > 20 {
		return 0, errRange
	}
	n, err := strconv.ParseInt(string(text), 10, 64)
	if err != nil {
		return 0, errRange
	}
	return n, nil
}

// size is an integer that must not be negative.
func (d *decoder) size() (int64, error) {
	n, err := d.int()
	if err == nil && n < 0 {
		return 0, errRange
	}
	return n, err
}

// items calls fn once per element of a list or dict; fn must consume it.
func (d *decoder) items(kind byte, fn func() error) error {
	c, err := d.peek()
	if err != nil {
		return err
	}
	if c != kind {
		return errType
	}
	if d.depth >= maxDepth {
		return errDepth
	}
	d.depth++
	d.pos++
	for {
		if c, err = d.peek(); err != nil {
			return err
		}
		if c == 'e' {
			d.pos++
			d.depth--
			return nil
		}
		if err = fn(); err != nil {
			return err
		}
	}
}

func (d *decoder) list(fn func() error) error { return d.items('l', fn) }

func (d *decoder) dict(fn func(key []byte) error) error {
	return d.items('d', func() error {
		key, err := d.str()
		if errors.Is(err, errType) {
			return errSyntax
		}
		if err != nil {
			return err
		}
		return fn(key)
	})
}

// fields reads a dict, calling fn for the known keys only. Everything else is
// skipped without being kept. A known key given twice is an error, since other
// readers may pick the other value.
func (d *decoder) fields(known []string, fn func(key string) error) error {
	var seen uint64
	return d.dict(func(key []byte) error {
		for i, k := range known {
			if k != string(key) {
				continue
			}
			if seen&(1<<i) != 0 {
				return errDuplicate
			}
			seen |= 1 << i
			return fn(k)
		}
		return d.skip()
	})
}

func (d *decoder) skip() error {
	c, err := d.peek()
	if err != nil {
		return err
	}
	switch {
	case c == 'i':
		_, err = d.digits()
	case c == 'l':
		err = d.list(d.skip)
	case c == 'd':
		err = d.dict(func([]byte) error { return d.skip() })
	case isDigit(c):
		_, err = d.str()
	default:
		err = errSyntax
	}
	return err
}
