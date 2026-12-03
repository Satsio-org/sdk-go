// Package setup builds the examples' client from environment variables:
//
//	SATSIO_URL      API root; default satsio.DefaultURL
//	SATSIO_KEY      API key and secret; leave out for public data only
//	SATSIO_SECRET
package setup

import (
	"os"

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
	return satsio.New(url, opts...)
}
