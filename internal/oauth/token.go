// Package oauth manages a single browser-authorized Codex account. It does not
// inspect the CLI's login cache or send credentials to the desktop renderer.
package oauth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const issuer = "https://auth.openai.com"

// Account contains secrets. Only expose Label, Plan and ExpiresAt to the UI.
type Account struct {
	Access, Refresh, AccountID, UserID, Label, Plan string
	ExpiresAt                                       time.Time
}

type provider struct {
	transport http.RoundTripper
}

func Refresh(ctx context.Context, old Account) (Account, error) {
	return provider{}.refresh(ctx, old)
}

func (p provider) refresh(ctx context.Context, old Account) (Account, error) {
	if old.AccountID == "" || old.Refresh == "" {
		return Account{}, errors.New("请先重新登录 Codex")
	}
	token, err := p.RefreshToken(ctx, old.Refresh)
	if err != nil {
		return Account{}, err
	}
	return accountFromToken(token, old)
}

// Token metadata is read only from this app's direct HTTPS response. Claims
// never grant local access. Discard parse errors rather than exposing claims.
func metadata(raw string) *OAuthIDTokenClaims {
	claims, err := DecodeIDToken(raw)
	if err != nil {
		return &OAuthIDTokenClaims{}
	}
	return claims
}

func accountFromToken(token *OAuthTokenResponse, old Account) (Account, error) {
	if token.AccessToken == "" || strings.ContainsAny(token.AccessToken, " \r\n\t") {
		return Account{}, errors.New("OpenAI 授权响应不完整，请重新登录")
	}
	accessClaims := metadata(token.AccessToken)
	access, id := accessClaims.GetUserInfo(), metadata(token.IDToken).GetUserInfo()
	account := Account{
		Access:    token.AccessToken,
		Refresh:   first(token.RefreshToken, old.Refresh),
		AccountID: first(access.ChatGPTAccountID, id.ChatGPTAccountID, old.AccountID),
		UserID:    first(access.ChatGPTUserID, access.UserID, id.ChatGPTUserID, id.UserID, old.UserID),
		Plan:      first(access.PlanType, id.PlanType, old.Plan),
		Label:     first(maskEmail(id.Email), old.Label, "Codex"),
	}
	if account.AccountID == "" || account.Refresh == "" ||
		strings.ContainsAny(account.AccountID, " \r\n\t") ||
		old.AccountID != "" && account.AccountID != old.AccountID ||
		old.UserID != "" && account.UserID != old.UserID {
		return Account{}, errors.New("无法确认 Codex 账号身份，请重新登录")
	}
	now := time.Now()
	seconds, err := token.ExpiresIn.Int64()
	switch {
	case token.ExpiresIn == "" && accessClaims.Exp > now.Unix():
		account.ExpiresAt = time.Unix(accessClaims.Exp, 0).UTC()
	case err == nil && seconds > 0 && seconds <= 365*24*60*60:
		account.ExpiresAt = now.Add(time.Duration(seconds) * time.Second).UTC()
	default:
		return Account{}, errors.New("授权有效期异常，请重新登录")
	}
	return account, nil
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func maskEmail(email string) string {
	user, domain, ok := strings.Cut(email, "@")
	if !ok || user == "" || domain == "" || strings.ContainsAny(domain, "@\r\n ") {
		return ""
	}
	r, _ := utf8.DecodeRuneInString(user)
	return string(r) + "***@" + domain
}
