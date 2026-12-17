package server

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// pgConnSecret is a libpq connection string split for a child process: Conn
// carries every parameter except the password, so it is safe on the command
// line (which other local users can read through ps or /proc/<pid>/cmdline);
// Password is handed over through a passfile instead.
type pgConnSecret struct {
	Conn     string
	Password string
}

// splitPGConnPassword removes the password from a libpq connection string in
// either form libpq accepts: a postgres:// or postgresql:// URI (userinfo or
// a password query parameter) or a keyword/value list.
func splitPGConnPassword(dsn string) (pgConnSecret, error) {
	dsn = strings.TrimSpace(dsn)
	lower := strings.ToLower(dsn)
	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") {
		return splitPGURIPassword(dsn)
	}
	if !strings.Contains(dsn, "=") {
		// libpq reads a value without "=" as a bare database name.
		return pgConnSecret{Conn: dsn}, nil
	}
	return splitPGKeywordPassword(dsn)
}

func splitPGURIPassword(dsn string) (pgConnSecret, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		// url.Error quotes the input, which would carry the password.
		return pgConnSecret{}, errors.New("invalid postgres connection URI")
	}
	var password string
	if u.User != nil {
		if p, ok := u.User.Password(); ok {
			password = p
		}
		if name := u.User.Username(); name != "" {
			u.User = url.User(name)
		} else {
			u.User = nil
		}
	}
	// The query is edited segment by segment rather than through url.Values:
	// Encode would turn %20 into '+' (which libpq's URI decoder keeps as a
	// literal plus) and ParseQuery silently drops pairs containing ';'. Every
	// segment other than password/passfile reaches the child byte for byte.
	segments := splitPGURIQuery(u.RawQuery)
	for _, seg := range segments {
		if seg.key == "password" {
			// libpq lets the query parameter override the userinfo password,
			// and the last occurrence of a keyword wins.
			password = seg.value
		}
	}
	kept := make([]string, 0, len(segments))
	for _, seg := range segments {
		switch {
		case seg.key == "password":
			continue
		case seg.key == "passfile" && password != "":
			// See splitPGKeywordPassword: a passfile parameter would shadow
			// the PGPASSFILE the password moves to.
			continue
		}
		kept = append(kept, seg.raw)
	}
	u.RawQuery = strings.Join(kept, "&")
	return pgConnSecret{Conn: u.String(), Password: password}, nil
}

// pgURIQuerySegment is one '&'-separated query parameter of a postgres URI:
// raw is the segment exactly as written; key and value are decoded the way
// libpq decodes them (only %XX escapes, '+' stays a plus sign).
type pgURIQuerySegment struct {
	raw   string
	key   string
	value string
}

func splitPGURIQuery(rawQuery string) []pgURIQuerySegment {
	if rawQuery == "" {
		return nil
	}
	parts := strings.Split(rawQuery, "&")
	out := make([]pgURIQuerySegment, 0, len(parts))
	for _, raw := range parts {
		seg := pgURIQuerySegment{raw: raw}
		rawKey, rawValue, _ := strings.Cut(raw, "=")
		if key, err := url.PathUnescape(rawKey); err == nil {
			seg.key = key
		} else {
			seg.key = rawKey
		}
		if value, err := url.PathUnescape(rawValue); err == nil {
			seg.value = value
		} else {
			seg.value = rawValue
		}
		out = append(out, seg)
	}
	return out
}

// splitPGKeywordPassword parses "key=value key='quoted value'" the way libpq
// does (backslash escapes, optional spaces around '=') and re-serialises the
// remaining parameters with every value single-quoted.
func splitPGKeywordPassword(dsn string) (pgConnSecret, error) {
	var (
		out      []string
		password string
		passfile string
	)
	i := 0
	n := len(dsn)
	skipSpace := func() {
		for i < n && isConnInfoSpace(dsn[i]) {
			i++
		}
	}
	for {
		skipSpace()
		if i >= n {
			break
		}
		start := i
		for i < n && dsn[i] != '=' && !isConnInfoSpace(dsn[i]) {
			i++
		}
		key := dsn[start:i]
		skipSpace()
		if key == "" || i >= n || dsn[i] != '=' {
			return pgConnSecret{}, fmt.Errorf("invalid postgres connection string: missing \"=\" after %q", key)
		}
		i++ // '='
		skipSpace()
		var value strings.Builder
		if i < n && dsn[i] == '\'' {
			i++
			closed := false
			for i < n {
				c := dsn[i]
				if c == '\\' && i+1 < n {
					value.WriteByte(dsn[i+1])
					i += 2
					continue
				}
				i++
				if c == '\'' {
					closed = true
					break
				}
				value.WriteByte(c)
			}
			if !closed {
				return pgConnSecret{}, fmt.Errorf("invalid postgres connection string: unterminated quoted value for %q", key)
			}
		} else {
			for i < n && !isConnInfoSpace(dsn[i]) {
				c := dsn[i]
				if c == '\\' && i+1 < n {
					value.WriteByte(dsn[i+1])
					i += 2
					continue
				}
				value.WriteByte(c)
				i++
			}
		}
		switch key {
		case "password":
			password = value.String()
			continue
		case "passfile":
			passfile = key + "=" + quoteConnInfoValue(value.String())
			continue
		}
		out = append(out, key+"="+quoteConnInfoValue(value.String()))
	}
	// An explicit password wins over a passfile in libpq, and the passfile
	// parameter would shadow the PGPASSFILE the password moves to, so the
	// passfile is kept only when there is no password.
	if password == "" && passfile != "" {
		out = append(out, passfile)
	}
	return pgConnSecret{Conn: strings.Join(out, " "), Password: password}, nil
}

func isConnInfoSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

func quoteConnInfoValue(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `'`, `\'`)
	return "'" + value + "'"
}

// writePGPassFile writes a mode-0600 passfile whose single wildcard entry
// matches any host, port, database and user, so libpq uses password for the
// one connection the child process opens. The caller removes the file.
func writePGPassFile(password string) (string, error) {
	f, err := os.CreateTemp("", "haruki-pgpass-*")
	if err != nil {
		return "", fmt.Errorf("create passfile: %w", err)
	}
	path := f.Name()
	escaped := strings.ReplaceAll(password, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `:`, `\:`)
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("chmod passfile: %w", err)
	}
	if _, err := f.WriteString("*:*:*:*:" + escaped + "\n"); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("write passfile: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("close passfile: %w", err)
	}
	return path, nil
}

// pgChildEnv returns the environment for a pg_dump/pg_restore child. With a
// passFile it is the parent's environment without inherited libpq password
// settings plus PGPASSFILE; without one it is nil, so the child inherits the
// parent's environment (including any operator-provided PGPASSFILE).
func pgChildEnv(passFile string) []string {
	if passFile == "" {
		return nil
	}
	parent := os.Environ()
	env := make([]string, 0, len(parent)+1)
	for _, kv := range parent {
		if strings.HasPrefix(kv, "PGPASSWORD=") || strings.HasPrefix(kv, "PGPASSFILE=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "PGPASSFILE="+passFile)
}
