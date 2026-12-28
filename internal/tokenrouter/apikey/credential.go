// Copyright (c) 2026 Wesley Liddick & TokenFlux. LGPL-3.0-or-later.
// TokenRouter b962b1d, 2026-12-25. From apikey/httpapi/authenticate.go. Use net/http, omit Google route.
package apikey

import (
	"net/http"
	"strings"
)

func Credential(h http.Header) string {
	credential := ""
	if header := h.Get("Authorization"); header != "" {
		parts := strings.SplitN(header, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			credential = strings.TrimSpace(parts[1])
		}
	}
	// Generic clients prefer a trimmed Bearer value, then raw compatible
	// Key headers. An unusable bearer value keeps the later header choices available.
	if credential == "" {
		credential = h.Get("x-api-key")
	}
	return credential
}
