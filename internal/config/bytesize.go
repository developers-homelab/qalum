package config

import (
	"fmt"
	"strconv"
	"strings"
)

// ByteSize is a byte count that accepts IEC suffixes as well as plain digits
// (CFG-009). The §15 example writes `maxRequestBody: 32MiB`; a plain uint64
// field rejects that, so the specification's own example would not load.
type ByteSize uint64

// iecUnits is ordered longest-suffix-first so that "KiB" is tried before "B".
var iecUnits = []struct {
	suffix string
	mult   uint64
}{
	{"TiB", 1 << 40},
	{"GiB", 1 << 30},
	{"MiB", 1 << 20},
	{"KiB", 1 << 10},
	{"B", 1},
}

// ParseByteSize reads a byte count. Plain digits are bytes; a recognised IEC
// suffix multiplies. Decimal suffixes (KB, MB) are deliberately absent: a
// configuration that means 1024 should say so unambiguously.
func ParseByteSize(s string) (ByteSize, error) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0, fmt.Errorf("empty size")
	}
	for _, u := range iecUnits {
		if !strings.HasSuffix(t, u.suffix) {
			continue
		}
		digits := strings.TrimSpace(strings.TrimSuffix(t, u.suffix))
		n, err := strconv.ParseUint(digits, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("size %q: %q is not a whole number", s, digits)
		}
		if n != 0 && n > ^uint64(0)/u.mult {
			return 0, fmt.Errorf("size %q overflows", s)
		}
		return ByteSize(n * u.mult), nil
	}
	n, err := strconv.ParseUint(t, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("size %q: want digits or a suffix of B, KiB, MiB, GiB, TiB", s)
	}
	return ByteSize(n), nil
}

// UnmarshalYAML lets the file use the same grammar the environment and command
// line use (CFG-009).
func (b *ByteSize) UnmarshalYAML(unmarshal func(any) error) error {
	var raw any
	if err := unmarshal(&raw); err != nil {
		return err
	}
	switch v := raw.(type) {
	case int:
		if v < 0 {
			return fmt.Errorf("size %d is negative", v)
		}
		*b = ByteSize(v)
	case uint64:
		*b = ByteSize(v)
	case string:
		n, err := ParseByteSize(v)
		if err != nil {
			return err
		}
		*b = n
	default:
		return fmt.Errorf("size: want a number or a string like 32MiB, got %T", raw)
	}
	return nil
}

// String renders the value back in the grammar it was read in, so a log or an
// error message reads the way the configuration does.
func (b ByteSize) String() string {
	n := uint64(b)
	if n == 0 {
		return "0"
	}
	for _, u := range iecUnits {
		if u.mult > 1 && n%u.mult == 0 {
			return strconv.FormatUint(n/u.mult, 10) + u.suffix
		}
	}
	return strconv.FormatUint(n, 10)
}
