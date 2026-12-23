package supplier

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/shopspring/decimal"
	"github.com/smartwalle/alipay/v3"
	"github.com/wechatpay-apiv3/wechatpay-go/core"
	"github.com/wechatpay-apiv3/wechatpay-go/core/option"
	"github.com/wechatpay-apiv3/wechatpay-go/utils"
)

// Use dedicated payout credentials. Never implicitly enable outgoing transfers
// when an operator only configured the upstream recharge provider.
func ConfiguredGateways() map[string]Gateway {
	result := map[string]Gateway{}
	if os.Getenv("HJ_ALIPAY_ENABLED") == "true" {
		if g, err := newAlipay(); err == nil {
			result["alipay"] = g
		} else {
			slog.Warn("supplier payouts: invalid Alipay configuration, disabled")
		}
	}
	if os.Getenv("HJ_WECHAT_ENABLED") == "true" {
		if g, err := newWechat(); err == nil {
			result["wechat"] = g
		} else {
			slog.Warn("supplier payouts: invalid WeChat configuration, disabled")
		}
	}
	return result
}

// Keep resolution inside the operator-configured mount, including symlink targets.
func readMountedSecret(path string) ([]byte, error) {
	if path == "" {
		return nil, ErrPayoutUnavailable
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(filepath.Base(path))
}

func WechatAppSecret() ([]byte, error) {
	return readMountedSecret(os.Getenv("HJ_WECHAT_APP_SECRET_FILE"))
}

type alipayGateway struct {
	client     *alipay.Client
	app, scene string
	report     []*alipay.TransferSceneReportInfo
}

func newAlipay() (*alipayGateway, error) {
	g := &alipayGateway{app: os.Getenv("HJ_ALIPAY_APP_ID"), scene: os.Getenv("HJ_ALIPAY_SCENE")}
	raw, err := readMountedSecret(os.Getenv("HJ_ALIPAY_PRIVATE_KEY_FILE"))
	if err != nil || g.app == "" || g.scene == "" || json.Unmarshal([]byte(os.Getenv("HJ_ALIPAY_REPORT_JSON")), &g.report) != nil || len(g.report) == 0 {
		return nil, ErrPayoutUnavailable
	}
	for _, item := range g.report {
		if item == nil || item.InfoType == "" || item.InfoContent == "" {
			return nil, ErrPayoutUnavailable
		}
	}
	g.client, err = alipay.New(g.app, strings.TrimSpace(string(raw)), true)
	if err != nil {
		return nil, err
	}
	if err = g.client.LoadAppCertPublicKeyFromFile(os.Getenv("HJ_ALIPAY_APP_CERT_FILE")); err != nil {
		return nil, err
	}
	if err = g.client.LoadAliPayRootCertFromFile(os.Getenv("HJ_ALIPAY_ROOT_CERT_FILE")); err != nil {
		return nil, err
	}
	if err = g.client.LoadAlipayCertPublicKeyFromFile(os.Getenv("HJ_ALIPAY_PUBLIC_CERT_FILE")); err != nil {
		return nil, err
	}
	return g, nil
}
func (g *alipayGateway) Identity() string { return "alipay:" + g.app }
func (g *alipayGateway) Transfer(ctx context.Context, o Order) (TransferResult, error) {
	res, err := g.client.FundTransUniTransfer(ctx, alipay.FundTransUniTransfer{
		OutBizNo: o.Number, TransAmount: decimal.NewFromInt(o.Cents).Shift(-2).StringFixed(2),
		ProductCode: "TRANS_ACCOUNT_NO_PWD", BizScene: "DIRECT_TRANSFER", OrderTitle: "供应商收益结算",
		PayeeInfo:         &alipay.PayeeInfo{Identity: o.Payee, IdentityType: "ALIPAY_LOGON_ID", Name: o.Name},
		TransferSceneName: g.scene, TransferSceneReportInfo: g.report,
	})
	if err != nil || res == nil || !res.IsSuccess() || res.OutBizNo != o.Number {
		return TransferResult{}, ErrPayoutUnavailable
	}
	return confirmedTransfer("alipay", res.Status, res.OrderId), nil
}
func (g *alipayGateway) Query(ctx context.Context, o Order) (TransferResult, error) {
	res, err := g.client.FundTransCommonQuery(ctx, alipay.FundTransCommonQuery{OutBizNo: o.Number, ProductCode: "TRANS_ACCOUNT_NO_PWD", BizScene: "DIRECT_TRANSFER"})
	if err != nil || res == nil || !res.IsSuccess() || res.OutBizNo != o.Number {
		return TransferResult{}, ErrPayoutUnavailable
	}
	amount, err := decimal.NewFromString(res.TransAmount)
	if err != nil || !amount.Shift(2).Equal(decimal.NewFromInt(o.Cents)) {
		return TransferResult{}, ErrConflict
	}
	return confirmedTransfer("alipay", res.Status, res.OrderId), nil
}

const wechatURL = "https://api.mch.weixin.qq.com/v3/fund-app/mch-transfer/transfer-bills"

type wechatGateway struct {
	client                         *core.Client
	pub                            *rsa.PublicKey
	app, merchant, publicID, scene string
	report                         []map[string]string
}

func newWechat() (*wechatGateway, error) {
	g := &wechatGateway{app: os.Getenv("HJ_WECHAT_APP_ID"), merchant: os.Getenv("HJ_WECHAT_MCH_ID"), publicID: os.Getenv("HJ_WECHAT_PUBLIC_KEY_ID"), scene: os.Getenv("HJ_WECHAT_SCENE_ID")}
	serial := os.Getenv("HJ_WECHAT_SERIAL")
	if g.app == "" || g.merchant == "" || g.publicID == "" || g.scene == "" || serial == "" || json.Unmarshal([]byte(os.Getenv("HJ_WECHAT_REPORT_JSON")), &g.report) != nil || len(g.report) == 0 {
		return nil, ErrPayoutUnavailable
	}
	for _, item := range g.report {
		if item["info_type"] == "" || item["info_content"] == "" {
			return nil, ErrPayoutUnavailable
		}
	}
	key, err := utils.LoadPrivateKeyWithPath(os.Getenv("HJ_WECHAT_PRIVATE_KEY_FILE"))
	if err != nil {
		return nil, err
	}
	g.pub, err = utils.LoadPublicKeyWithPath(os.Getenv("HJ_WECHAT_PUBLIC_KEY_FILE"))
	if err != nil {
		return nil, err
	}
	g.client, err = core.NewClient(context.Background(), option.WithWechatPayPublicKeyAuthCipher(g.merchant, serial, key, g.publicID, g.pub))
	return g, err
}
func (g *wechatGateway) Identity() string { return "wechat:" + g.merchant + ":" + g.app }
func (g *wechatGateway) Transfer(ctx context.Context, o Order) (TransferResult, error) {
	name, err := utils.EncryptOAEPWithPublicKey(o.Name, g.pub)
	if err != nil {
		return TransferResult{}, err
	}
	body := map[string]any{"appid": g.app, "out_bill_no": o.Number, "transfer_scene_id": g.scene,
		"openid": o.Payee, "user_name": name, "transfer_amount": o.Cents, "transfer_remark": "供应商收益结算", "transfer_scene_report_infos": g.report}
	headers := http.Header{}
	headers.Set("Wechatpay-Serial", g.publicID)
	result, err := g.client.Request(ctx, http.MethodPost, wechatURL, headers, nil, body, "application/json")
	return g.response(o, result, err, false)
}
func (g *wechatGateway) Query(ctx context.Context, o Order) (TransferResult, error) {
	result, err := g.client.Get(ctx, wechatURL+"/out-bill-no/"+o.Number)
	return g.response(o, result, err, true)
}
func (g *wechatGateway) response(o Order, result *core.APIResult, err error, query bool) (TransferResult, error) {
	if result != nil && result.Response != nil && result.Response.Body != nil {
		defer func() { _ = result.Response.Body.Close() }()
	}
	if err != nil || result == nil || result.Response == nil || result.Response.Body == nil {
		return TransferResult{}, ErrPayoutUnavailable
	}
	var v struct {
		Number    string `json:"out_bill_no"`
		Reference string `json:"transfer_bill_no"`
		State     string `json:"state"`
		Package   string `json:"package_info"`
		Cents     int64  `json:"transfer_amount"`
		Merchant  string `json:"mch_id"`
		OpenID    string `json:"openid"`
		App       string `json:"appid"`
	}
	if json.NewDecoder(io.LimitReader(result.Response.Body, 65536)).Decode(&v) != nil || v.Number != o.Number {
		return TransferResult{}, ErrConflict
	}
	if query && (v.Cents != o.Cents || v.Merchant != g.merchant || v.OpenID != o.Payee || v.App != g.app) {
		return TransferResult{}, ErrConflict
	}
	out := confirmedTransfer("wechat", v.State, v.Reference)
	if v.State == "WAIT_USER_CONFIRM" && v.Package != "" {
		out.Confirm = &Confirmation{AppID: g.app, Merchant: g.merchant, Package: v.Package}
	}
	return out, nil
}
func confirmedTransfer(channel, state, ref string) TransferResult {
	switch state {
	case "SUCCESS":
		if strings.TrimSpace(ref) != "" {
			return TransferResult{State: "paid", Reference: fmt.Sprintf("%s:%s", channel, ref)}
		}
	case "FAIL", "CANCELLED":
		return TransferResult{State: "failed"}
	}
	return TransferResult{State: "processing"}
}
