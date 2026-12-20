package shellx

// The SELECT-only guard of the SQL family, ported from godisktalk
// (internal/sqlx/guard.go, read-only mode only). It is the first of several
// barriers: the helper runs it before anything starts, the host runs it to fail
// fast, the connection asks for ApplicationIntent=ReadOnly, every query runs in
// a transaction that is always rolled back, and the login should only have read
// rights (the last one is the real boundary).
//
// One statement, starting with SELECT or WITH. Comments, string literals
// (including PostgreSQL-style dollar quotes and Oracle q-quotes, so nothing
// hides in them) and quoted identifiers are masked first; then any write, DDL,
// exec or session keyword anywhere rejects the query. A few column names are
// therefore reserved: quote them.

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type queryNotAllowed struct{ Msg string }

func (e *queryNotAllowed) Error() string { return "REJECTED: " + e.Msg }

func notAllowed(format string, args ...any) error {
	return &queryNotAllowed{Msg: fmt.Sprintf(format, args...)}
}

// blockedWords are statement keywords that change data, schema, permissions,
// server state or session state, or run arbitrary code. Matched as whole
// words after literals, comments and quoted identifiers are removed. This is
// the union across engines - the base list is T-SQL's, plus the statements of
// PostgreSQL, Snowflake and Oracle.
var blockedWords = map[string]bool{
	// DML
	"INSERT": true, "UPDATE": true, "DELETE": true, "MERGE": true, "INTO": true,
	"WRITETEXT": true, "UPDATETEXT": true, "BULK": true, "UPSERT": true,
	// DDL
	"CREATE": true, "ALTER": true, "DROP": true, "TRUNCATE": true, "RENAME": true,
	// DCL / security
	"GRANT": true, "REVOKE": true, "DENY": true,
	// procedural / code execution / remote
	"EXEC": true, "EXECUTE": true, "SP_EXECUTESQL": true, "OPENROWSET": true,
	"OPENQUERY": true, "OPENDATASOURCE": true, "OPENXML": true, "DECLARE": true,
	"SET": true, "USE": true, "GO": true, "WAITFOR": true, "CALL": true, "DO": true,
	// transactions / session
	"BEGIN": true, "COMMIT": true, "ROLLBACK": true, "SAVE": true, "TRAN": true,
	"TRANSACTION": true, "SAVEPOINT": true, "RELEASE": true, "PREPARE": true,
	"DEALLOCATE": true, "RESET": true, "DISCARD": true, "LOCK": true, "CONNECT": true,
	// server / storage admin
	"DBCC": true, "BACKUP": true, "RESTORE": true, "SHUTDOWN": true, "KILL": true,
	"RECONFIGURE": true, "CHECKPOINT": true, "ENABLE": true, "DISABLE": true,
	"RECEIVE": true, "SEND": true,
	"COPY": true, "VACUUM": true, "CLUSTER": true, "REINDEX": true, "REFRESH": true,
	"NOTIFY": true, "LISTEN": true, "UNLISTEN": true, "ATTACH": true, "DETACH": true,
	"IMPORT": true, "LOAD": true, "PUT": true, "GET": true, "REMOVE": true,
	"UNDROP": true, "UNLOAD": true, "OPTIMIZE": true, "PURGE": true, "FLASHBACK": true,
	"AUDIT": true, "NOAUDIT": true,
}

// Not blocked on purpose (common column names, harmless without a statement
// keyword): OPEN, CLOSE, FETCH (OFFSET ... FETCH NEXT), RETURN, GOTO, COMMENT,
// ANALYZE.

var (
	sqlWordRe     = regexp.MustCompile(`[A-Za-z_@#][A-Za-z0-9_@#$]*`)
	nextValueRe   = regexp.MustCompile(`(?i)\bNEXT\s+VALUE\s+FOR\b`)
	sqlTrailingRe = regexp.MustCompile(`[\s;]+$`)
	dollarTagRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// dollarQuoteTag returns the opening tag ("$$" or "$tag$") when s starts with
// a dollar-quoted string opener, else "".
func dollarQuoteTag(s string) string {
	if len(s) < 2 || s[0] != '$' {
		return ""
	}
	end := strings.IndexByte(s[1:], '$')
	if end < 0 {
		return ""
	}
	tag := s[1 : 1+end]
	if tag == "" {
		return "$$"
	}
	if dollarTagRe.MatchString(tag) {
		return "$" + tag + "$"
	}
	return ""
}

// maskSQL replaces comments with spaces and literals / quoted identifiers with
// tokens. It handles T-SQL nested /* */ comments and [identifiers], ” escapes
// in strings, "" in "identifiers", PostgreSQL/Snowflake dollar quotes and
// Oracle q-quoted strings.
func maskSQL(sql string) (string, error) {
	var out strings.Builder
	i, n := 0, len(sql)
	for i < n {
		c := sql[i]
		var nxt byte
		if i+1 < n {
			nxt = sql[i+1]
		}
		switch {
		case c == '-' && nxt == '-':
			j := strings.IndexByte(sql[i:], '\n')
			if j < 0 {
				i = n
			} else {
				i += j
			}
			out.WriteByte(' ')
		case c == '/' && nxt == '*':
			depth := 1
			i += 2
			for i < n && depth > 0 {
				if strings.HasPrefix(sql[i:], "/*") {
					depth, i = depth+1, i+2
				} else if strings.HasPrefix(sql[i:], "*/") {
					depth, i = depth-1, i+2
				} else {
					i++
				}
			}
			if depth > 0 {
				return "", notAllowed("unterminated /* comment")
			}
			out.WriteByte(' ')
		case c == '\'' || c == '"' || c == '[':
			closing := c
			if c == '[' {
				closing = ']'
			}
			i++
			for {
				if i >= n {
					return "", notAllowed("unterminated %c literal/identifier", c)
				}
				// A backslash escape (PostgreSQL E'...', MySQL-ish writers) skips
				// the next byte: conservative, it only masks more.
				if c == '\'' && sql[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if sql[i] == closing {
					if i+1 < n && sql[i+1] == closing {
						i += 2 // escaped quote
						continue
					}
					i++
					break
				}
				i++
			}
			if c == '\'' {
				out.WriteString(" __LIT__ ")
			} else {
				out.WriteString(" __ID__ ")
			}
		case c == '$' && dollarQuoteTag(sql[i:]) != "":
			tag := dollarQuoteTag(sql[i:])
			rest := sql[i+len(tag):]
			end := strings.Index(rest, tag)
			if end < 0 {
				return "", notAllowed("unterminated dollar-quoted string")
			}
			i += len(tag) + end + len(tag)
			out.WriteString(" __LIT__ ")
		case (c == 'q' || c == 'Q') && nxt == '\'' && i+2 < n:
			// Oracle q-quoted literal: q'[...]', q'{...}', q'(...)', q'<...>', q'X...X'
			open := sql[i+2]
			closing := open
			switch open {
			case '[':
				closing = ']'
			case '{':
				closing = '}'
			case '(':
				closing = ')'
			case '<':
				closing = '>'
			}
			j := i + 3
			for j < n && !(sql[j] == closing && j+1 < n && sql[j+1] == '\'') {
				j++
			}
			if j >= n {
				return "", notAllowed("unterminated q-quoted string")
			}
			i = j + 2
			out.WriteString(" __LIT__ ")
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String(), nil
}

// startWords are the first statement words accepted.
var startWords = map[string]bool{"SELECT": true, "WITH": true}

// ValidateSelect returns the query (minus trailing semicolons and white space)
// when it is a single read-only statement, else a *queryNotAllowed error. False
// positives are possible (an unbracketed column named `lock`): wrap such names in
// [brackets] or double quotes.
func ValidateSelect(sql string) (string, error) {
	if strings.TrimSpace(sql) == "" {
		return "", notAllowed("empty query")
	}
	masked, err := maskSQL(sql)
	if err != nil {
		return "", err
	}
	body := strings.TrimSpace(masked)
	for strings.HasSuffix(body, ";") {
		body = strings.TrimSpace(strings.TrimSuffix(body, ";"))
	}
	if strings.Contains(body, ";") {
		return "", notAllowed("only one statement is allowed (found ';')")
	}
	first := sqlWordRe.FindString(strings.TrimLeft(body, "( \t\r\n"))
	if first == "" || !startWords[strings.ToUpper(first)] {
		return "", notAllowed("query must start with SELECT or WITH")
	}
	for _, m := range sqlWordRe.FindAllString(body, -1) {
		w := strings.ToUpper(m)
		if blockedWords[w] {
			return "", notAllowed("keyword %s is not allowed (read-only: SELECT only)", w)
		}
		if strings.HasPrefix(w, "XP_") || strings.HasPrefix(w, "SP_") {
			return "", notAllowed("system/extended procedure %s is not allowed", m)
		}
	}
	if nextValueRe.MatchString(body) {
		return "", notAllowed("NEXT VALUE FOR changes a sequence; not allowed")
	}
	return sqlTrailingRe.ReplaceAllString(sql, ""), nil
}

// IsNotAllowed reports whether err is a refusal by the guard.
func IsNotAllowed(err error) bool {
	var e *queryNotAllowed
	return errors.As(err, &e)
}
