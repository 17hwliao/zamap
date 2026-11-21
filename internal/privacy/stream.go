package privacy

import (
	"regexp"
	"strings"
)

var markerShape = regexp.MustCompile(`^\{\{AGM_PRIV_[0-9a-f]{0,32}(?:_[0-9]{0,3}(?:\}\}?)?)?$`)

// RestoreStream restores complete markers and returns the trailing bytes that
// might still be an unfinished marker. The caller should prepend the tail to the
// next stream chunk.
func (p *Placeholders) RestoreStream(text string) (out string, tail string, err error) {
	cut := len(text)
	maxSuffix := len(markerPrefix) + 32 + 1 + 3 + 2
	start := len(text) - maxSuffix
	if start < 0 {
		start = 0
	}
	for index := start; index < len(text); index++ {
		suffix := text[index:]
		if markerPrefixPartial(suffix) {
			cut = index
			break
		}
	}
	out, err = p.RestoreDisplayText(text[:cut], false)
	if err != nil {
		return "", "", err
	}
	return out, text[cut:], nil
}

func markerPrefixPartial(value string) bool {
	if value == "" {
		return false
	}
	if strings.HasPrefix(markerPrefix, value) {
		return true
	}
	if !strings.HasPrefix(value, markerPrefix) || markerSyntax.MatchString(value) {
		return false
	}
	return markerShape.MatchString(value)
}
