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

package template_tests

import (
	"bytes"
	"html/template"
	"path/filepath"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
)

const authenticatorTemplatesDir = "../images/dex-authenticator/templates"

// authenticatorErrorPageData is the data the error page writer of oauth2-proxy gives error.html
// (pkg/app/pagewriter/error_page.go, patch 015).
type authenticatorErrorPageData struct {
	Title       string
	Message     string
	ProxyPrefix string
	StatusCode  int
	Redirect    string
	RequestID   string
	Footer      template.HTML
	Version     string
	Lang        string
	LogoData    template.HTML
}

// renderAuthenticatorErrorPage renders error.html with the functions the page writer gives it
// (pkg/app/pagewriter/templates.go).
func renderAuthenticatorErrorPage(data authenticatorErrorPageData) string {
	t, err := template.New("").Funcs(template.FuncMap{
		"ToUpper":   strings.ToUpper,
		"ToLower":   strings.ToLower,
		"HasPrefix": strings.HasPrefix,
	}).ParseFiles(filepath.Join(authenticatorTemplatesDir, "error.html"))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())

	var out bytes.Buffer
	ExpectWithOffset(1, t.ExecuteTemplate(&out, "error.html", data)).To(Succeed())
	return out.String()
}

var _ = Describe("Module :: user-authn :: dex-authenticator pages", func() {
	heading := regexp.MustCompile(`(?s)<h2 class="content-title">\s*(.*?)\s*</h2>`)
	refresh := regexp.MustCompile(`<meta http-equiv="refresh" content="([^"]*)">`)
	// The no-cyrillic checks keep Cyrillic out of the Go sources, so the Russian texts are checked for
	// being Russian and for differing from the English ones.
	russian := regexp.MustCompile(`\p{Cyrillic}`)

	page := func(code int, message, lang string) string {
		return renderAuthenticatorErrorPage(authenticatorErrorPageData{
			Title: "t", Message: message, ProxyPrefix: "/dex-authenticator", StatusCode: code,
			Redirect: "https://app.example.com/page?x=1", RequestID: "request-id", Lang: lang,
		})
	}
	title := func(html string) string {
		match := heading.FindStringSubmatch(html)
		ExpectWithOffset(1, match).To(HaveLen(2), html)
		return match[1]
	}

	Context("a user without the access the application requires (403)", func() {
		It("names the missing access, offers to check again and to sign in as another user, in both languages", func() {
			for _, lang := range []string{"en", "ru"} {
				html := page(403, "Access check denied", lang)
				Expect(html).To(ContainSubstring(`action="/dex-authenticator/sign_in"`), lang)
				Expect(html).To(ContainSubstring(`name="rd" value="https://app.example.com/page?x=1"`), lang)
				Expect(html).To(ContainSubstring(`href="/dex-authenticator/sign_out"`), lang)
				Expect(refresh.MatchString(html)).To(BeFalse(), "%s: a deny does not try again by itself", lang)
			}
			en, ru := title(page(403, "Access check denied", "en")), title(page(403, "Access check denied", "ru"))
			Expect(en).To(Equal("No access to this application"))
			Expect(russian.MatchString(ru)).To(BeTrue())
			Expect(ru).NotTo(Equal(en))
		})

		It("is not the page of another 403", func() {
			Expect(title(page(403, "Access check denied", "en"))).NotTo(Equal(title(page(403, "Forbidden", "en"))))
			Expect(page(403, "Forbidden", "en")).NotTo(ContainSubstring("/dex-authenticator/sign_out"))
		})
	})

	Context("a check that could not be answered (503)", func() {
		It("goes back to the application after 10 seconds, in both languages", func() {
			for _, lang := range []string{"en", "ru"} {
				html := page(503, "Access check unavailable", lang)
				match := refresh.FindStringSubmatch(html)
				Expect(match).To(HaveLen(2), lang)
				Expect(match[1]).To(Equal("10; url=https://app.example.com/page?x=1"), lang)
				Expect(html).To(ContainSubstring(`href="https://app.example.com/page?x=1"`), lang)
			}
			en, ru := title(page(503, "Access check unavailable", "en")), title(page(503, "Access check unavailable", "ru"))
			Expect(en).To(Equal("Access check is temporarily unavailable"))
			Expect(russian.MatchString(ru)).To(BeTrue())
			Expect(ru).NotTo(Equal(en))
		})

		It("goes back to the root without an address to go back to", func() {
			html := renderAuthenticatorErrorPage(authenticatorErrorPageData{
				Message: "Access check unavailable", ProxyPrefix: "/dex-authenticator", StatusCode: 503, Lang: "en",
			})
			Expect(refresh.FindStringSubmatch(html)).To(Equal([]string{`<meta http-equiv="refresh" content="10; url=/">`, "10; url=/"}))
		})

		It("is the only page that tries again by itself", func() {
			for _, tc := range []struct {
				code    int
				message string
			}{
				{503, "The session cannot be checked now, try again later"},
				{403, "Access check denied"},
				{403, "Login Failed: The upstream identity provider returned an error"},
				{401, ""},
				{500, "Internal Server Error"},
			} {
				Expect(refresh.MatchString(page(tc.code, tc.message, "en"))).To(BeFalse(), "%d %s", tc.code, tc.message)
			}
		})
	})

	It("keeps an address to go back to that would break out of the attribute escaped", func() {
		html := renderAuthenticatorErrorPage(authenticatorErrorPageData{
			Message: "Access check unavailable", ProxyPrefix: "/dex-authenticator", StatusCode: 503, Lang: "en",
			Redirect: `/x"><script>alert(1)</script>`,
		})
		Expect(html).NotTo(ContainSubstring("<script>"))
	})
})
