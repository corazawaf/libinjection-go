package libinjection

import "testing"

// NUL is whitespace to the C tokenizer: h5_is_white uses
// strchr(" \t\n\v\f\r", ch), and strchr also matches the NUL that terminates
// the accept set. h5_skip_white spells it out as "case 0x00: /* IE only */".
// The expected values below were produced by the C implementation
// (libinjection/libinjection master).

// TestH5NullSplitsAttributeName pins the token stream: a NUL inside an
// attribute name ends the token, so "hre\x00f" is two attribute names and the
// value binds to the second one.
func TestH5NullSplitsAttributeName(t *testing.T) {
	got := nextTokenInfos("<a hre\x00f=\"javascript:alert(1)\">", html5FlagsDataState)
	checkTokens(t, got,
		h5TokenInfo{typ: html5TypeTagNameOpen, len: 1}, // a
		h5TokenInfo{typ: html5TypeAttrName, len: 3},    // hre
		h5TokenInfo{typ: html5TypeAttrName, len: 1},    // f
		h5TokenInfo{typ: html5TypeAttrValue, len: 19},  // javascript:alert(1)
		h5TokenInfo{typ: html5TypeTagNameClose, len: 1},
	)
}

func TestIsXSSNullWhitespaceParity(t *testing.T) {
	cases := []struct {
		name, input string
		want        bool
	}{
		// A NUL splits the attribute name, so none of these names reaches
		// the blacklist and the value is never judged as a URL.
		{"NUL inside href", "<a hre\x00f=\"javascript:alert(1)\">", false},
		{"NUL inside background", "<BODY B\x00ACKGROUND=\"javascript:alert('XSS')\">", false},
		{"NUL inside onerror", "<img onerr\x00or=alert(1)>", false},
		// A NUL ends an unquoted attribute value, so onerror here is its own
		// attribute, not a tail of the src value.
		{"NUL ends unquoted value", "<img src=x\x00onerror=alert(1)>", true},
		// Unchanged behavior around the fix.
		{"plain href", "<a href=\"javascript:alert(1)\">", true},
		{"plain onerror", "<img onerror=alert(1)>", true},
		{"NUL inside tag name is still ignored", "<scr\x00ipt>alert(1)</script>", true},
		{"NUL inside URL scheme is still ignored", "<a href=\"java\x00script:alert(1)\">", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsXSS(c.input); got != c.want {
				t.Errorf("IsXSS(%q) = %v, want %v", c.input, got, c.want)
			}
		})
	}
}
