package logging

import (
	"time"

	"github.com/containers/kubernetes-mcp-server/pkg/config"
)

// klogHeaderPrefixLen is the fixed byte length of the klog header prefix before
// "file:line] ": "Lmmdd hh:mm:ss.uuuuuu PPPPPPP " (1+4+1+8+1+6+1+7+1 = 30).
const klogHeaderPrefixLen = 30

const rfc3339MicroLayout = "2006-01-02T15:04:05.000000Z07:00"

// formatLogLine rewrites a klog-formatted log line's header prefix according to
// format. When format is empty or "klog", or when p does not begin with a valid
// klog header, p is returned unchanged without allocation. p is never modified.
func formatLogLine(p []byte, format string, now time.Time) []byte {
	var layout string
	switch format {
	case "", config.LogTimestampFormatKlog:
		return p
	case config.LogTimestampFormatISO8601:
		layout = time.RFC3339
	case config.LogTimestampFormatRFC3339Nano:
		layout = rfc3339MicroLayout
	case config.LogTimestampFormatDateTime:
		layout = time.DateTime
	default:
		return p
	}

	if len(p) < klogHeaderPrefixLen {
		return p
	}

	severity, ok := klogSeverityName(p[0])
	if !ok {
		return p
	}

	if p[5] != ' ' || p[8] != ':' || p[11] != ':' || p[14] != '.' || p[21] != ' ' || p[29] != ' ' {
		return p
	}

	month, ok := parseTwoDigits(p[1], p[2])
	if !ok || month < 1 || month > 12 {
		return p
	}
	day, ok := parseTwoDigits(p[3], p[4])
	if !ok || day < 1 || day > 31 {
		return p
	}
	hour, ok := parseTwoDigits(p[6], p[7])
	if !ok || hour > 23 {
		return p
	}
	minute, ok := parseTwoDigits(p[9], p[10])
	if !ok || minute > 59 {
		return p
	}
	second, ok := parseTwoDigits(p[12], p[13])
	if !ok || second > 59 {
		return p
	}
	usec, ok := parseSixDigits(p[15:21])
	if !ok {
		return p
	}
	if !isKlogPIDField(p[22:29]) {
		return p
	}

	year := resolveYear(now, time.Month(month))
	ts := time.Date(year, time.Month(month), day, hour, minute, second, usec*1000, now.Location())

	rest := p[klogHeaderPrefixLen:]
	out := make([]byte, 0, len(layout)+1+len(severity)+1+len(rest))
	out = ts.AppendFormat(out, layout)
	out = append(out, ' ')
	out = append(out, severity...)
	out = append(out, ' ')
	out = append(out, rest...)
	return out
}

func klogSeverityName(c byte) (string, bool) {
	switch c {
	case 'I':
		return "INFO", true
	case 'W':
		return "WARN", true
	case 'E':
		return "ERROR", true
	case 'F':
		return "FATAL", true
	default:
		return "", false
	}
}

func parseTwoDigits(a, b byte) (int, bool) {
	if a < '0' || a > '9' || b < '0' || b > '9' {
		return 0, false
	}
	return int(a-'0')*10 + int(b-'0'), true
}

func parseSixDigits(b []byte) (int, bool) {
	v := 0
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		v = v*10 + int(c-'0')
	}
	return v, true
}

// isKlogPIDField reports whether b (length 7) is a right-aligned space-padded
// positive/non-negative integer as emitted by klog's nDigits(7, ..., ' ').
func isKlogPIDField(b []byte) bool {
	seenDigit := false
	for _, c := range b {
		if c == ' ' {
			if seenDigit {
				return false
			}
			continue
		}
		if c < '0' || c > '9' {
			return false
		}
		seenDigit = true
	}
	return seenDigit
}

// resolveYear infers the year for a klog month/day timestamp relative to now,
// handling year-boundary transitions between December and January.
func resolveYear(now time.Time, headerMonth time.Month) int {
	year := now.Year()
	if now.Month() == time.January && headerMonth == time.December {
		return year - 1
	}
	if now.Month() == time.December && headerMonth == time.January {
		return year + 1
	}
	return year
}
