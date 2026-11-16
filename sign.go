package satsio

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// Sign returns the X-SIGNATURE value for a request:
// hex(HMAC-SHA256(secret, timestamp + method + requestURI + body)).
// requestURI is the path with its query string, exactly as sent,
// e.g. /api/v1/ext/orders/open?symbol=BTC_USDT. body is the raw bytes sent.
func Sign(secret, timestamp, method, requestURI string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + method + requestURI))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
