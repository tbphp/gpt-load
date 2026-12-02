package outboundproxy

import (
	"context"
	"encoding/base64"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/maximhq/bifrost/core/network"
)

// HTTPSDialContext opens a TLS-protected CONNECT tunnel even for plain HTTP targets.
func HTTPSDialContext(endpoint *url.URL) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, _ string, address string) (net.Conn, error) {
		conn, err := network.DialViaProxy(ctx, endpoint, address)
		if err != nil && endpoint.User != nil {
			message := redactProxyUserinfo(endpoint.User, err.Error())
			if message != err.Error() {
				err = redactedProxyError{message: message, cause: err}
			}
		}
		return conn, err
	}
}

// RedactHTTPSProxyError hides credentials that a rejected CONNECT can echo.
func RedactHTTPSProxyError(effective Effective, message string) string {
	if effective.Config.Mode != ModeCustom {
		return message
	}
	endpoint, err := url.Parse(effective.Config.URL)
	if err != nil || endpoint.Scheme != "https" || endpoint.User == nil {
		return message
	}
	return redactProxyUserinfo(endpoint.User, message)
}

func redactProxyUserinfo(user *url.Userinfo, message string) string {
	username := user.Username()
	password, _ := user.Password()
	if username == "" || password == "" {
		return message
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	escaped := user.String()
	escapedUser, escapedPassword, _ := strings.Cut(escaped, ":")
	secrets := []string{escaped, encoded, escapedUser, escapedPassword, username, password}
	slices.SortFunc(secrets, func(left, right string) int { return len(right) - len(left) })
	replacements := make([]string, 0, 2*len(secrets))
	for _, secret := range secrets {
		replacements = append(replacements, secret, "[REDACTED]")
	}
	return strings.NewReplacer(replacements...).Replace(message)
}

type redactedProxyError struct {
	message string
	cause   error
}

func (err redactedProxyError) Error() string { return err.message }
func (err redactedProxyError) Unwrap() error { return err.cause }
