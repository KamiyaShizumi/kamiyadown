package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"kamiyadown/common"
	"regexp"
	"strings"
)

const (
	SchemaVersion = 1
	CLIVersion    = common.VersionTag
)

// Stable exit codes shared by direct commands and `kdown session` JSONL responses.
const (
	ExitOK                = 0
	ExitError             = 1
	ExitUsage             = 2
	ExitAuthOrConfirm     = 3
	ExitBackendOrEnv      = 4
	ExitCanceledOrTimeout = 5
)

type CLIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
	Details any    `json:"details,omitempty"`
}

type Envelope struct {
	SchemaVersion int       `json:"schema_version"`
	Command       string    `json:"command"`
	ExitCode      int       `json:"exit_code"`
	OK            bool      `json:"ok"`
	ID            any       `json:"id,omitempty"`
	Data          any       `json:"data,omitempty"`
	Error         *CLIError `json:"error,omitempty"`
}

func NewOKEnvelope(command string, data any) Envelope {
	return Envelope{
		SchemaVersion: SchemaVersion,
		Command:       command,
		ExitCode:      ExitOK,
		OK:            true,
		Data:          data,
	}
}

func NewErrorEnvelope(command string, exitCode int, code, message, hint string, details any) Envelope {
	if exitCode == ExitOK {
		exitCode = ExitError
	}
	return Envelope{
		SchemaVersion: SchemaVersion,
		Command:       command,
		ExitCode:      exitCode,
		OK:            false,
		Error: &CLIError{
			Code:    code,
			Message: RedactSecrets(message),
			Hint:    RedactSecrets(hint),
			Details: details,
		},
	}
}

func WriteEnvelope(w io.Writer, env Envelope, pretty bool) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if pretty {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(env); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

var (
	secretKVPattern = regexp.MustCompile(`(?i)\b(SESSDATA|bili_jct|DedeUserID|access_token|refresh_token|qrcode_key|downloadToken|download_token|csrfToken|csrf_token|recoveryCode|recovery_code|token|key|sign|auth_key)=([^&\s"',;}\]]+)`)
	bearerPattern   = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._\-+/=]+`)
	cookiePattern   = regexp.MustCompile(`(?i)(Cookie|Set-Cookie):\s*[^\r\n]+`)
)

// RedactSecrets strips cookies, tokens, QR keys, and pairing/recovery secrets from text.
func RedactSecrets(s string) string {
	if s == "" {
		return ""
	}
	out := cookiePattern.ReplaceAllString(s, `$1: [REDACTED]`)
	out = bearerPattern.ReplaceAllString(out, `Bearer [REDACTED]`)
	out = secretKVPattern.ReplaceAllString(out, `$1=[REDACTED]`)
	return out
}

// EscapeCSVCell prevents spreadsheet formula injection on untrusted text values.
func EscapeCSVCell(val string) string {
	s := strings.ReplaceAll(val, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	if s != "" {
		switch s[0] {
		case '=', '+', '-', '@', '\t':
			s = "'" + s
		}
	}
	return s
}
