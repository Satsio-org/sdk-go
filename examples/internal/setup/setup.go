// Package setup builds the examples' client from environment variables:
//
//	SATSIO_URL      API root; default satsio.DefaultURL
//	SATSIO_KEY      API key and secret; leave out for public data only
//	SATSIO_SECRET
//
// For a server behind Cloudflare Access (such as stage), also set one of:
//
//	SATSIO_CF_AUTH  the CF_Authorization cookie: the token alone, or the whole
//	                Cookie header copied from the browser (quote it)
//	CF_ACCESS_CLIENT_ID, CF_ACCESS_CLIENT_SECRET  a service token
package setup

import (
	"errors"
	"net/http"
	"os"
	"strings"

	satsio "github.com/Satsio-org/sdk-go"
)

// Client returns a client configured from the environment.
func Client() (*satsio.Client, error) {
	url := os.Getenv("SATSIO_URL")
	if url == "" {
		url = satsio.DefaultURL
	}
	var opts []satsio.Option
	if key := os.Getenv("SATSIO_KEY"); key != "" {
		opts = append(opts, satsio.WithAPIKey(key, os.Getenv("SATSIO_SECRET")))
	}
	if v := os.Getenv("SATSIO_CF_AUTH"); v != "" {
		token, err := cfToken(v)
		if err != nil {
			return nil, err
		}
		opts = append(opts, satsio.WithHeader("Cookie", "CF_Authorization="+token))
	}
	if id := os.Getenv("CF_ACCESS_CLIENT_ID"); id != "" {
		opts = append(opts,
			satsio.WithHeader("CF-Access-Client-Id", id),
			satsio.WithHeader("CF-Access-Client-Secret", os.Getenv("CF_ACCESS_CLIENT_SECRET")))
	}
	return satsio.New(url, opts...)
}

// cfToken takes the CF_Authorization value out of a whole Cookie header, so
// other cookies in it (such as a website login) are never sent.
func cfToken(v string) (string, error) {
	v = strings.TrimSpace(v)
	if !strings.Contains(v, "=") {
		return v, nil // the token alone (a JWT has no '=')
	}
	cookies, err := http.ParseCookie(v)
	if err == nil {
		for _, c := range cookies {
			if c.Name == "CF_Authorization" {
				return c.Value, nil
			}
		}
	}
	return "", errors.New("SATSIO_CF_AUTH has no CF_Authorization cookie; quote the value, since a shell stops at ';'")
}
