package supplier

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wechatpay-apiv3/wechatpay-go/core"
)

func TestSupplierPayoutResponses(t *testing.T) {
	g := &wechatGateway{app: "app", merchant: "merchant"}
	o := Order{Number: "abc", Cents: 200, Recipient: Recipient{Payee: "openid", Name: "test"}}
	result := func(v string) *core.APIResult {
		return &core.APIResult{Response: &http.Response{Body: io.NopCloser(strings.NewReader(v))}}
	}
	pending, err := g.response(o, result(`{"out_bill_no":"abc","transfer_bill_no":"wx123","state":"WAIT_USER_CONFIRM","package_info":"test-only"}`), nil, false)
	require.NoError(t, err)
	require.Equal(t, "processing", pending.State)
	require.Equal(t, "test-only", pending.Confirm.Package)
	paid := `{"appid":"app","mch_id":"merchant","openid":"openid","out_bill_no":"abc","transfer_bill_no":"wx123","state":"SUCCESS","transfer_amount":200}`
	completed, err := g.response(o, result(paid), nil, true)
	require.NoError(t, err)
	require.Equal(t, "paid", completed.State)
	require.Equal(t, "wechat:wx123", completed.Reference)
	o.Cents = 500
	_, err = g.response(o, result(paid), nil, true)
	require.ErrorIs(t, err, ErrConflict)
	require.Equal(t, "processing", confirmedTransfer("alipay", "SUCCESS", "").State)
	require.Equal(t, "processing", confirmedTransfer("alipay", "UNKNOWN", "").State)
	require.Equal(t, "paid", confirmedTransfer("alipay", "SUCCESS", "ref").State)
	require.Equal(t, "failed", confirmedTransfer("wechat", "CANCELLED", "ref").State)
}

func TestSupplierMountedSecret(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "app-secret")
	require.NoError(t, os.WriteFile(inside, []byte("test-fixture"), 0600))
	data, err := readMountedSecret(inside)
	require.NoError(t, err)
	require.Equal(t, []byte("test-fixture"), data)
	link := filepath.Join(t.TempDir(), "escape")
	if err = os.Symlink(inside, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	_, err = readMountedSecret(link)
	require.Error(t, err)
}
