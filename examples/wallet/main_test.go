package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shopspring/decimal"

	satsio "github.com/Satsio-org/sdk-go"
)

// An unclear error may hide a withdrawal that went through, so withdraw must
// check the history and never resend with a new ID.
func TestWithdrawUnclearReply(t *testing.T) {
	const (
		sent        = `{"data":[{"id":"w1","to_address":"Tdst","amount":"10","fee":"1","net_amount":"9","status":"PENDING","created_at":"2026-11-02T00:00:00Z"}]}`
		empty       = `{"data":[]}`
		unconfirmed = `{"error_code":6102,"message":"Error occurred while sending request"}`
	)
	for _, tt := range []struct {
		name          string
		status        int
		body, history string
		wantID        string // "" means an error
		wantErr       string
		wantSends     int
	}{
		{"6102, in the history", 400, unconfirmed, sent, "w1", "", 1},
		{"504, in the history", 504, "Gateway Timeout", sent, "w1", "", 1},
		{"504 every time", 504, "Gateway Timeout", empty, "", "may have gone through", 3},
		{"6102, then the ID is used", 400, unconfirmed, empty, "", "already used", 2},
		{"refused", 400, `{"error_code":1505,"message":"bad"}`, sent, "", "code 1505", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var ids []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				status, body := http.StatusOK, tt.history
				if r.Method == http.MethodPost {
					var req struct {
						ID string `json:"client_withdraw_id"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					ids = append(ids, req.ID)
					status, body = tt.status, tt.body
					if tt.body == unconfirmed && len(ids) > 1 { // the server used up the ID
						status, body = http.StatusConflict, `{"error_code":5006,"message":"dup"}`
					}
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			c, err := satsio.New(srv.URL, satsio.WithAPIKey("k", "s"))
			if err != nil {
				t.Fatal(err)
			}
			res, err := withdraw(context.Background(), c, satsio.WithdrawRequest{
				Asset: "USDT", Network: "TRON", ToAddress: "Tdst", Amount: decimal.NewFromInt(10),
			})
			if res.ID != tt.wantID || (err == nil) != (tt.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("withdraw = %+v, %v", res, err)
			}
			if len(ids) != tt.wantSends {
				t.Errorf("sent %d times, want %d", len(ids), tt.wantSends)
			}
			for _, id := range ids {
				if id != ids[0] {
					t.Errorf("resent with a new ID: %v", ids)
				}
			}
		})
	}
}
