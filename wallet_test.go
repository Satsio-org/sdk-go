package satsio

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// Bodies copy what the backend wallet handlers write.
func TestWallet(t *testing.T) {
	const p = "/api/v1/ext"
	var calls []call
	pg := `"pagination":{"total_count":1,"page":2,"limit":5,"total_pages":1}`
	c := newTestClient(t, signedRoute(t, map[string]string{
		"GET " + p + "/deposit/address?asset=USDT&network=TRON": `{"asset":"USDT","network":"TRON","address":"T123","memo":null}`,
		"GET " + p + "/deposit/address?asset=XRP&network=XRP":   `{"asset":"XRP","network":"XRP","address":"r123","memo":"42"}`,
		"GET " + p + "/deposit/history?asset=USDT&from=2026-11-01T00%3A00%3A00Z&limit=5&page=2": `{"data":[{"id":"d1","asset":"USDT",
			"network":"TRON","block_number":null,"from_address":"Tx","to_address":"T123","tx_hash":"h","status":"CONFIRMED",
			"amount":"25.5","created_at":"2026-11-02T00:00:00Z","explorer_url":null}],` + pg + `}`,
		"GET " + p + "/withdraw/history?network=TRON&status=PENDING": `{"data":[{"id":"w1","asset":"USDT","network":"TRON",
			"to_address":"Tdst","amount":"10","fee":"1","net_amount":"9","tx_hash":null,"status":"PENDING","memo":null,
			"error":null,"created_at":"2026-11-02T00:00:00Z","explorer_url":null}],` + pg + `}`,
		"POST " + p + "/withdraw/estimate": `{"asset":"USDT","network":"TRON","amount":"10","fee":"1","net_amount":"9"}`,
		"POST " + p + "/withdraw":          `{"id":"w1","status":"PENDING"}`,
	}, &calls))
	ctx := context.Background()

	addr, err := c.DepositAddress(ctx, "USDT", "TRON")
	if err != nil || addr != (DepositAddress{Asset: "USDT", Network: "TRON", Address: "T123"}) {
		t.Errorf("DepositAddress = %+v, %v", addr, err)
	}
	addr, err = c.DepositAddress(ctx, "XRP", "XRP")
	if err != nil || addr.Memo == nil || *addr.Memo != "42" {
		t.Errorf("DepositAddress with memo = %+v, %v", addr, err)
	}
	created := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	dp, err := c.DepositHistory(ctx, WalletFilter{Asset: "USDT", From: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), Page: 2, Limit: 5})
	if err != nil || len(dp.Items) != 1 || !dp.Items[0].Amount.Equal(dec("25.5")) || dp.Items[0].BlockNumber != nil || !dp.Items[0].CreatedAt.Equal(created) || dp.Page != 2 {
		t.Errorf("DepositHistory = %+v, %v", dp, err)
	}
	wp, err := c.WithdrawHistory(ctx, WalletFilter{Network: "TRON", Status: "PENDING"})
	if err != nil || len(wp.Items) != 1 || !wp.Items[0].NetAmount.Equal(dec("9")) || wp.Items[0].TxHash != nil || !wp.Items[0].CreatedAt.Equal(created) {
		t.Errorf("WithdrawHistory = %+v, %v", wp, err)
	}

	est, err := c.EstimateWithdraw(ctx, WithdrawEstimateRequest{Asset: "USDT", Network: "TRON", Amount: dec("10")})
	if err != nil || !est.Fee.Equal(dec("1")) {
		t.Errorf("EstimateWithdraw = %+v, %v", est, err)
	}
	res, err := c.Withdraw(ctx, WithdrawRequest{Asset: "USDT", Network: "TRON", ToAddress: "Tdst",
		Amount: dec("10"), ExpectedFee: est.Fee, ClientWithdrawID: "bot-1"})
	if err != nil || res != (WithdrawResult{"w1", "PENDING"}) {
		t.Errorf("Withdraw = %+v, %v", res, err)
	}

	bodies := map[string]string{}
	for _, cl := range calls {
		bodies[cl.uri] = cl.body
	}
	if got, want := bodies[p+"/withdraw/estimate"], `{"asset":"USDT","network":"TRON","amount":"10"}`; got != want {
		t.Errorf("estimate body = %s, want %s", got, want)
	}
	if got, want := bodies[p+"/withdraw"], `{"asset":"USDT","network":"TRON","to_address":"Tdst","amount":"10","expected_fee":"1","client_withdraw_id":"bot-1"}`; got != want {
		t.Errorf("withdraw body = %s, want %s", got, want)
	}
}

func TestWithdrawChecksClientID(t *testing.T) {
	c := newTestClient(t, signedRoute(t, nil, nil)) // any request fails the test
	for _, id := range []string{"", string(make([]byte, 65))} {
		if _, err := c.Withdraw(context.Background(), WithdrawRequest{ClientWithdrawID: id}); err == nil {
			t.Errorf("Withdraw accepted ClientWithdrawID of length %d", len(id))
		}
	}
	if _, err := c.DepositAddress(context.Background(), "", "TRON"); err == nil {
		t.Error("DepositAddress accepted an empty asset")
	}
	if _, err := c.DepositAddress(context.Background(), "USDT", ""); err == nil {
		t.Error("DepositAddress accepted an empty network")
	}
}

func TestWithdrawErrors(t *testing.T) {
	tests := []struct {
		body      string
		code      int
		duplicate bool
		details   string
	}{
		{`{"error_code":5006,"message":"client_withdraw_id already used"}`, CodeDuplicateWithdrawID, true, ""},
		{`{"error_code":6103,"message":"Withdrawal fee changed, please re-estimate","details":{"expected_fee":"1","current_fee":"1.2"}}`,
			CodeWithdrawFeeChanged, false, `{"expected_fee":"1","current_fee":"1.2"}`},
	}
	for _, tt := range tests {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(tt.body))
		})
		_, err := c.Withdraw(context.Background(), WithdrawRequest{ClientWithdrawID: "x"})
		var e *APIError
		if !errors.As(err, &e) || e.Code != tt.code || IsDuplicateWithdraw(err) != tt.duplicate || string(e.Details) != tt.details {
			t.Errorf("err = %#v", err)
		}
	}
}
