/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package registryupstream

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
)

// The proxy a probe goes through: the cluster's, the one the nodes pull through. Under names
// of its own, because under the standard ones it would also carry the controller's own API
// traffic, which goes to an address the cluster's noProxy list does not have to name.
const (
	envHTTPProxy  = "REGISTRY_PROBE_HTTP_PROXY"
	envHTTPSProxy = "REGISTRY_PROBE_HTTPS_PROXY"
	envNoProxy    = "REGISTRY_PROBE_NO_PROXY"
)

// maxTokenResponse bounds what is read of a token service's answer: a token is a few
// kilobytes, and the answer comes from a host anyone may name.
const maxTokenResponse = 1 << 20

// Failure is a probe that did not pass: the reason of the Verified condition, and what the
// writer of the object is told.
type Failure struct {
	Reason  string
	Message string
}

func (f *Failure) Error() string { return f.Message }

func unreachable(format string, args ...any) *Failure {
	return &Failure{Reason: registryv1alpha1.ReasonUnreachable, Message: fmt.Sprintf(format, args...)}
}

func authFailed(format string, args ...any) *Failure {
	return &Failure{Reason: registryv1alpha1.ReasonAuthFailed, Message: fmt.Sprintf(format, args...)}
}

// Result is what a probe that passed found out.
type Result struct {
	// CredentialsChecked is whether the registry took the credentials. A registry that
	// answers an anonymous client, or credentials that are not set, leave them unchecked.
	CredentialsChecked bool
}

// Prober checks a registry address.
type Prober interface {
	// Probe returns a nil error when the address answers as a registry and accepts the
	// credentials, and a *Failure otherwise.
	Probe(ctx context.Context, endpoint *registryv1alpha1.Endpoint) (Result, error)
}

// HTTPProber probes over the registry HTTP API, the way `docker login` checks a registry:
// GET /v2/, and when it asks for authentication, the credentials are sent the way it asks,
// through the token service for Bearer, and /v2/ is asked again with them.
//
// Credentials are checked when they are given. Without them the probe stops at /v2/
// answering: a registry asking for authentication may still serve its public repositories
// to an anonymous client, and which ones it serves is not known here.
type HTTPProber struct {
	// Timeout bounds one probe, every request of it together.
	Timeout time.Duration
	// Proxy picks the proxy of a request; nil goes direct.
	Proxy func(*http.Request) (*url.URL, error)
}

var _ Prober = (*HTTPProber)(nil)

// NewHTTPProber is a prober going through the proxy the environment names for probes.
func NewHTTPProber() *HTTPProber {
	return &HTTPProber{Timeout: 20 * time.Second, Proxy: proxyFromEnvironment()}
}

func proxyFromEnvironment() func(*http.Request) (*url.URL, error) {
	config := httpproxy.Config{
		HTTPProxy:  os.Getenv(envHTTPProxy),
		HTTPSProxy: os.Getenv(envHTTPSProxy),
		NoProxy:    os.Getenv(envNoProxy),
	}
	if config.HTTPProxy == "" && config.HTTPSProxy == "" {
		return nil
	}
	proxyFor := config.ProxyFunc()
	return func(request *http.Request) (*url.URL, error) { return proxyFor(request.URL) }
}

func (p *HTTPProber) Probe(ctx context.Context, endpoint *registryv1alpha1.Endpoint) (Result, error) {
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client, err := p.client(endpoint)
	if err != nil {
		return Result{}, &Failure{Reason: registryv1alpha1.ReasonProbeFailed, Message: err.Error()}
	}
	// One transport per probe: the next one is a minute away at the soonest.
	defer client.CloseIdleConnections()
	versionURL := baseURL(endpoint) + "/v2/"

	status, header, err := get(ctx, client, versionURL, "")
	if err != nil {
		return Result{}, unreachable("%s did not answer: %v", versionURL, err)
	}
	switch status {
	case http.StatusOK:
		// Anonymous registry: nothing refuses the credentials, whatever they are.
		return Result{}, nil
	case http.StatusUnauthorized:
	default:
		return Result{}, unreachable("%s answered %d %s, and a registry answers 200 or 401", versionURL, status, http.StatusText(status))
	}
	if endpoint.Auth.IsEmpty() {
		return Result{}, nil
	}

	challenges := header.Values("WWW-Authenticate")
	ch, ok := pickChallenge(challenges)
	if !ok {
		return Result{}, authFailed("%s asks for authentication with %q, and a registry asks for Basic or Bearer",
			versionURL, strings.Join(challenges, ", "))
	}
	switch ch.scheme {
	case "basic":
		err = checkVersion(ctx, client, versionURL, basicAuthorization(endpoint.Auth), "the credentials")
	default:
		var token string
		if token, err = fetchToken(ctx, client, endpoint, ch); err == nil {
			err = checkVersion(ctx, client, versionURL, "Bearer "+token, "the token issued for the credentials")
		}
	}
	if err != nil {
		return Result{}, err
	}
	return Result{CredentialsChecked: true}, nil
}

// pickChallenge takes Bearer, then Basic, out of the challenges of a WWW-Authenticate, one
// per header line, as containerd reads them.
func pickChallenge(headers []string) (challenge, bool) {
	var basic *challenge
	for _, header := range headers {
		ch := parseChallenge(header)
		switch ch.scheme {
		case "bearer":
			return ch, true
		case "basic":
			if basic == nil {
				basic = &ch
			}
		}
	}
	if basic != nil {
		return *basic, true
	}
	return challenge{}, false
}

func (p *HTTPProber) client(endpoint *registryv1alpha1.Endpoint) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = p.Proxy
	if strings.TrimSpace(endpoint.CA) != "" {
		// On top of the system roots, as containerd takes the ca of a hosts.toml: the token
		// service of a registry is often on another host, signed by a public authority.
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM([]byte(endpoint.CA)) {
			return nil, errors.New("spec.upstream.ca holds no certificate")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{Transport: transport, CheckRedirect: noDowngrade}, nil
}

// noDowngrade follows redirects as the default client does, except from HTTPS to plain HTTP:
// a request may carry the credentials, and the client keeps them on a redirect to the same
// host.
func noDowngrade(request *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if via[0].URL.Scheme == "https" && request.URL.Scheme != "https" {
		return fmt.Errorf("redirected from HTTPS to %s", request.URL.Redacted())
	}
	return nil
}

// checkVersion asks /v2/ again with an authorization, which it has to take.
func checkVersion(ctx context.Context, client *http.Client, versionURL, authorization, what string) error {
	status, _, err := get(ctx, client, versionURL, authorization)
	if err != nil {
		return unreachable("%s did not answer: %v", versionURL, err)
	}
	switch status {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return authFailed("%s refused %s with %d %s", versionURL, what, status, http.StatusText(status))
	default:
		return unreachable("%s answered %d %s to %s", versionURL, status, http.StatusText(status), what)
	}
}

// fetchToken asks the token service the challenge names for a token with the credentials. No
// scope is asked for, as `docker login` asks none: the question is whether the account is
// accepted, not what it may pull.
func fetchToken(ctx context.Context, client *http.Client, endpoint *registryv1alpha1.Endpoint, ch challenge) (string, error) {
	realm, err := url.Parse(ch.params["realm"])
	if err != nil || realm.Host == "" || (realm.Scheme != "https" && realm.Scheme != "http") {
		return "", authFailed("%s names the token service %q, which is not an HTTP URL", endpoint.Host, ch.params["realm"])
	}
	// The credentials go to the token service: not in the clear when the registry itself is
	// asked over TLS.
	if realm.Scheme == "http" && endpoint.Scheme != registryv1alpha1.SchemeHTTP {
		return "", authFailed("%s names the token service %s over plain HTTP, and the credentials are not sent there "+
			"from a registry asked over HTTPS", endpoint.Host, realm.Redacted())
	}
	query := realm.Query()
	if service := ch.params["service"]; service != "" {
		query.Set("service", service)
	}
	if endpoint.Auth.Username != "" {
		query.Set("account", endpoint.Auth.Username)
	}
	realm.RawQuery = query.Encode()
	tokenURL := realm.String()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, tokenURL, nil)
	if err != nil {
		return "", &Failure{Reason: registryv1alpha1.ReasonProbeFailed, Message: err.Error()}
	}
	request.Header.Set("Authorization", basicAuthorization(endpoint.Auth))
	response, err := client.Do(request)
	if err != nil {
		return "", unreachable("%s did not answer: %v", tokenService(realm, endpoint), unwrapURLError(err))
	}
	defer drain(response)

	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", authFailed("%s refused the credentials with %d %s",
			tokenService(realm, endpoint), response.StatusCode, http.StatusText(response.StatusCode))
	default:
		return "", unreachable("%s answered %d %s",
			tokenService(realm, endpoint), response.StatusCode, http.StatusText(response.StatusCode))
	}

	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxTokenResponse)).Decode(&body); err != nil {
		return "", authFailed("%s answered with no token: %v", tokenService(realm, endpoint), err)
	}
	token := body.Token
	if token == "" {
		token = body.AccessToken
	}
	if token == "" {
		return "", authFailed("%s answered with an empty token", tokenService(realm, endpoint))
	}
	return token, nil
}

// tokenService names the token service in a message, and its host only when it is not the
// registry's own.
func tokenService(realm *url.URL, endpoint *registryv1alpha1.Endpoint) string {
	if strings.EqualFold(realm.Host, endpoint.Host) {
		return "the token service of " + endpoint.Host
	}
	return "the token service " + realm.Host + " of " + endpoint.Host
}

func get(ctx context.Context, client *http.Client, target, authorization string) (int, http.Header, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, unwrapURLError(err)
	}
	drain(response)
	return response.StatusCode, response.Header, nil
}

// unwrapURLError drops the "Get <url>:" prefix the message names the URL in already.
func unwrapURLError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

func drain(response *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxTokenResponse))
	_ = response.Body.Close()
}

func baseURL(endpoint *registryv1alpha1.Endpoint) string {
	scheme := "https"
	if endpoint.Scheme == registryv1alpha1.SchemeHTTP {
		scheme = "http"
	}
	return scheme + "://" + endpoint.Host
}

// basicAuthorization is the Basic header of the credentials. The pre-encoded form wins, as it
// does on the nodes; the arbitration has checked that both forms name the same pair.
func basicAuthorization(auth *registryv1alpha1.Auth) string {
	if auth.Auth != "" {
		return "Basic " + auth.Auth
	}
	request := &http.Request{Header: http.Header{}}
	request.SetBasicAuth(auth.Username, auth.Password)
	return request.Header.Get("Authorization")
}

// challenge is one challenge of a WWW-Authenticate header.
type challenge struct {
	// scheme is lower-cased: "basic", "bearer", or whatever else was offered.
	scheme string
	params map[string]string
}

// parseChallenge reads one challenge, `Scheme key="value", key=value`: a WWW-Authenticate line
// of a registry carries one.
func parseChallenge(header string) challenge {
	header = strings.TrimSpace(header)
	scheme, rest, _ := strings.Cut(header, " ")
	ch := challenge{scheme: strings.ToLower(scheme), params: map[string]string{}}
	for rest = strings.TrimSpace(rest); rest != ""; {
		key, after, found := strings.Cut(rest, "=")
		if !found {
			break
		}
		key = strings.ToLower(strings.TrimSpace(key))
		after = strings.TrimLeft(after, " ")
		var value string
		if strings.HasPrefix(after, `"`) {
			value, after = readQuoted(after[1:])
		} else {
			value, after, _ = strings.Cut(after, ",")
			value = strings.TrimSpace(value)
		}
		if _, known := ch.params[key]; !known {
			ch.params[key] = value
		}
		rest = strings.TrimLeft(strings.TrimSpace(after), ",")
		rest = strings.TrimSpace(rest)
	}
	return ch
}

// readQuoted reads a quoted string up to its closing quote, unescaping \x, and returns it with
// what follows the quote.
func readQuoted(s string) (string, string) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			}
		case '"':
			return b.String(), s[i+1:]
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String(), ""
}
