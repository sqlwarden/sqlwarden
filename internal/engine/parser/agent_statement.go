package parser

import "strings"

// HasExtraAgentDelimiter reports whether SQL has a semicolon other than a final
// terminator or one inside an unambiguous single-quoted literal. It is a backstop
// for the engine classifier, not a statement count or authorization decision.
func HasExtraAgentDelimiter(sql string) bool {
	body := strings.TrimSuffix(strings.TrimSpace(sql), ";")
	if !strings.Contains(body, ";") {
		return false
	}
	// This exception uses only literal syntax shared by the supported engines.
	// When there is an internal semicolon, fail closed at any alternative quote,
	// comment, escape, or prefix that could change where a database sees it.
	quoted := false
	for i := 0; i < len(body); i++ {
		b := body[i]
		if b == '\\' || b == 0 {
			return true
		}
		if quoted {
			if b == '\'' {
				if i+1 < len(body) && body[i+1] == '\'' {
					i++
				} else {
					quoted = false
				}
			}
			continue
		}
		if b == '\'' {
			if i > 0 && !strings.ContainsRune(" \t\n\r(,=<>!+*/%|&^-~", rune(body[i-1])) {
				return true
			}
			quoted = true
			continue
		}
		if !plainAgentSQLByte(b) || strings.HasPrefix(body[i:], "--") || strings.HasPrefix(body[i:], "/*") {
			return true
		}
	}
	return quoted
}

func plainAgentSQLByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' ||
		strings.ContainsRune("_ \t\n\r(),.=<>!+*/%|&^-~?", rune(b))
}
