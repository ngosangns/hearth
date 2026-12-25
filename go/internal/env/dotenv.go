package env

import (
	"os"
	"strings"
)

// parseDotenv implements the dotenvy semantics hearth relies on: comments,
// `export ` prefixes, single/double quoted values, escapes in double quotes,
// and ${VAR} interpolation resolved against earlier entries then the process
// environment.
func parseDotenv(text string) map[string]string {
	out := map[string]string{}
	var keyOrder []string
	lookup := func(name string) (string, bool) {
		if v, ok := out[name]; ok {
			return v, true
		}
		v, ok := os.LookupEnv(name)
		return v, ok
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		rest := strings.TrimPrefix(trimmed, "export ")
		eq := strings.IndexByte(rest, '=')
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(rest[:eq])
		val := strings.TrimSpace(rest[eq+1:])
		var parsed string
		quoted, isQuoted := quotedValue(val)
		switch {
		case isQuoted && val[0] == '\'':
			parsed = quoted
		case isQuoted:
			parsed = expandDoubleQuoted(quoted, lookup)
		default:
			// Unquoted: strip trailing comment after whitespace.
			if idx := strings.Index(val, " #"); idx >= 0 {
				val = val[:idx]
			}
			parsed = interpolate(strings.TrimSpace(val), lookup)
		}
		if _, exists := out[key]; !exists {
			keyOrder = append(keyOrder, key)
		}
		out[key] = parsed
	}
	return out
}

// quotedValue returns what is between the quotes of a quoted value. A comment
// may follow the closing quote; a value with anything else after its first
// closing quote is quoted only when it also ends in one.
func quotedValue(val string) (string, bool) {
	if val == "" || (val[0] != '\'' && val[0] != '"') {
		return "", false
	}
	quote := val[0]
	for i := 1; i < len(val); i++ {
		if quote == '"' && val[i] == '\\' {
			i++
			continue
		}
		if val[i] != quote {
			continue
		}
		after := val[i+1:]
		trimmed := strings.TrimSpace(after)
		if after == "" || (trimmed != after && strings.HasPrefix(trimmed, "#")) {
			return val[1:i], true
		}
		break
	}
	if len(val) >= 2 && val[len(val)-1] == quote {
		return val[1 : len(val)-1], true
	}
	return "", false
}

// expandDoubleQuoted resolves escapes and ${VAR} in one pass, so `\$` stays a
// literal dollar.
func expandDoubleQuoted(s string, lookup func(string) (string, bool)) string {
	var b strings.Builder
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			continue
		}
		var literal string
		switch s[i+1] {
		case 'n':
			literal = "\n"
		case 't':
			literal = "\t"
		case 'r':
			literal = "\r"
		case '\\', '"', '$':
			literal = s[i+1 : i+2]
		default:
			literal = s[i : i+2]
		}
		b.WriteString(interpolate(s[start:i], lookup))
		b.WriteString(literal)
		i++
		start = i + 1
	}
	b.WriteString(interpolate(s[start:], lookup))
	return b.String()
}

func interpolate(s string, lookup func(string) (string, bool)) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
			if end := strings.IndexByte(s[i+2:], '}'); end >= 0 {
				name := s[i+2 : i+2+end]
				if v, ok := lookup(name); ok {
					b.WriteString(v)
				}
				i += 2 + end
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
