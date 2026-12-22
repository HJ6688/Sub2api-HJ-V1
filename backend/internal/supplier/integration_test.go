package supplier_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/supplier"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// The opt-in DSN points at a test server. Create a disposable database so the
// upstream migration runner never operates on an existing application's data.
func isolatedDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("HJ_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set HJ_TEST_DATABASE_URL to a PostgreSQL test server with CREATEDB")
	}
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Contains(t, []string{"postgres", "postgresql"}, u.Scheme)
	root, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, root.Close()) })
	name := fmt.Sprintf("hj_test_%d", time.Now().UnixNano())
	_, err = root.Exec("CREATE DATABASE " + pq.QuoteIdentifier(name))
	require.NoError(t, err)
	t.Cleanup(func() { _, e := root.Exec("DROP DATABASE " + pq.QuoteIdentifier(name)); require.NoError(t, e) })
	u.Path = "/" + name
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, repository.ApplyMigrations(context.Background(), db))
	return db
}

type fakeProbe struct {
	db     *sql.DB
	t      *testing.T
	result string
	calls  int
}

func (p *fakeProbe) RunTestBackground(ctx context.Context, id int64, _ string) (*service.ScheduledTestResult, error) {
	p.calls++
	// Other sessions (including the scheduler) must not see the probe row.
	var n int
	require.NoError(p.t, p.db.QueryRowContext(ctx, "SELECT count(*) FROM accounts WHERE id=$1", id).Scan(&n))
	require.Zero(p.t, n)
	require.NotNil(p.t, dbent.TxFromContext(ctx))
	return &service.ScheduledTestResult{Status: p.result}, nil
}

type fakeGateway struct {
	sends, queries int
	order          supplier.Order
}

func (g *fakeGateway) Identity() string { return "merchant-test:wxapp" }
func (g *fakeGateway) Transfer(_ context.Context, o supplier.Order) (supplier.TransferResult, error) {
	g.sends++
	g.order = o
	return supplier.TransferResult{}, context.DeadlineExceeded
}
func (g *fakeGateway) Query(_ context.Context, o supplier.Order) (supplier.TransferResult, error) {
	g.queries++
	if o != g.order {
		return supplier.TransferResult{}, supplier.ErrInvalid
	}
	return supplier.TransferResult{State: "paid", Reference: "test-ref"}, nil
}

func TestSupplierEndToEnd(t *testing.T) {
	ctx := context.Background()
	db := isolatedDB(t)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	ar := repository.NewAdminAccountRepository(client, db, nil)
	gr := repository.NewAdminGroupRepository(client, db)
	cfg := &config.Config{}
	cfg.Totp.EncryptionKey = strings.Repeat("ab", 32)
	secrets, err := repository.NewAESEncryptor(cfg)
	require.NoError(t, err)
	admin := service.NewAdminService(cfg, nil, gr, ar, nil, nil, nil, nil, nil, nil, nil, nil, nil, client, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	s := supplier.New(db, client, admin, ar, secrets)
	insert := func(query string, args ...any) int64 {
		t.Helper()
		var id int64
		require.NoError(t, db.QueryRow(query+" RETURNING id", args...).Scan(&id))
		return id
	}
	newUser := func(name string) int64 {
		return insert("INSERT INTO users(email,password_hash,balance) VALUES($1,'test-only',100)", name+"@example.invalid")
	}
	owner, actor, consumer := newUser("supplier"), newUser("operator"), newUser("customer")
	gateway := &fakeGateway{}
	s.WithGateways(map[string]supplier.Gateway{"alipay": gateway})
	settings, err := s.Settings(ctx)
	require.NoError(t, err)
	require.Equal(t, 7, settings.HoldDays)
	require.Equal(t, "10.00000000", settings.Minimum)
	settings.HoldDays = 0
	settings.Exchange = "7.20"
	settings.FeeMode = "percent"
	settings.FeeValue = "1"
	require.NoError(t, s.SaveSettings(ctx, actor, settings))
	require.ErrorIs(t, s.SaveSettings(ctx, actor, settings), supplier.ErrConflict)
	group := insert("INSERT INTO groups(name,platform) VALUES('existing','openai')")
	req := supplier.Submission{Name: "test", Platform: "openai", Type: "apikey", Credentials: map[string]any{"api_key": "dummy-test-only"}, OperationID: "submit-first", Consent: true}
	id, err := s.Submit(ctx, owner, req)
	require.NoError(t, err)
	duplicate, err := s.Submit(ctx, owner, req)
	require.NoError(t, err)
	require.Equal(t, id, duplicate)
	_, err = s.Submit(ctx, consumer, req)
	require.ErrorIs(t, err, supplier.ErrConflict)
	require.ErrorIs(t, s.ChangeAccountState(ctx, consumer, id, "retire", false), supplier.ErrNotFound)
	review := supplier.Review{Action: "approve", GroupIDs: []int64{group}, ShareBPS: 7000, Priority: 50, Concurrency: 3}
	require.NoError(t, s.ReviewAccount(ctx, actor, id, review))
	list, err := s.Accounts(ctx, owner, false, 50, 0)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.NotContains(t, fmt.Sprint(list), "dummy-test-only")
	nativeID, ok := list[0]["account_id"].(float64)
	require.True(t, ok)
	native := int64(nativeID)
	a, err := ar.GetByID(ctx, native)
	require.NoError(t, err)
	require.True(t, a.Schedulable)
	require.Contains(t, a.GroupIDs, group)
	billing := repository.NewUsageBillingRepository(client, db)
	cmd := func(r string, cost float64, user int64) *service.UsageBillingCommand {
		zero := 0.0
		return &service.UsageBillingCommand{AccountStatsCostUSD: &zero, UserID: user, APIKeyID: 99, AccountID: native, RequestID: r, Model: "test", BalanceCost: cost, InputTokens: 500, OutputTokens: 200, CacheReadTokens: 100}
	}
	result, err := billing.Apply(ctx, cmd("single", 20, consumer))
	require.NoError(t, err)
	require.True(t, result.Applied)
	result, err = billing.Apply(ctx, cmd("single", 20, consumer))
	require.NoError(t, err)
	require.False(t, result.Applied)
	outcomes, err := billing.ApplyBatch(ctx, []*service.UsageBillingCommand{cmd("batch-1", 20, consumer), cmd("batch-2", 10, consumer)})
	require.NoError(t, err)
	for _, o := range outcomes {
		require.NoError(t, o.Err)
		require.True(t, o.Result.Applied)
	}
	_, err = billing.Apply(ctx, cmd("self", 5, owner))
	require.NoError(t, err)
	summary, err := s.Summary(ctx, owner)
	require.NoError(t, err)
	require.Equal(t, float64(4), summary["requests"])
	require.Equal(t, "35.00000000", summary["available"])
	require.Equal(t, float64(3200), summary["tokens"])
	q, err := s.Quote(ctx, "30")
	require.NoError(t, err)
	require.Equal(t, int64(216), q.FeeCents)
	require.Equal(t, int64(21384), q.NetCents)
	ids := make([]int64, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ids[i], errs[i] = s.Withdraw(ctx, owner, supplier.WithdrawalRequest{Amount: "30", Channel: "alipay", Payee: "recipient@example.invalid", Name: "test", Revision: q.Revision, NetCents: q.NetCents, OperationID: fmt.Sprintf("withdraw-%d", i)})
		}(i)
	}
	wg.Wait()
	success := 0
	if errs[0] != nil {
		success = 1
	}
	require.NoError(t, errs[success])
	require.ErrorIs(t, errs[1-success], supplier.ErrFunds)
	w := ids[success]
	require.NoError(t, s.Freeze(ctx, actor, owner, true, "check"))
	require.ErrorIs(t, s.ChangeWithdrawal(ctx, actor, w, "approve", "", true), supplier.ErrFunds)
	require.NoError(t, s.Freeze(ctx, actor, owner, false, "checked"))
	require.NoError(t, s.ChangeWithdrawal(ctx, actor, w, "approve", "", true))
	require.ErrorIs(t, s.ChangeWithdrawal(ctx, actor, w, "paid", "", true), supplier.ErrInvalid)
	require.NoError(t, s.ChangeWithdrawal(ctx, actor, w, "approve", "", true))
	require.Equal(t, 1, gateway.sends)
	require.Equal(t, q.NetCents, gateway.order.Cents)
	require.ErrorIs(t, s.ChangeWithdrawal(ctx, owner, w, "cancel", "", false), supplier.ErrConflict)
	summary, err = s.Summary(ctx, owner)
	require.NoError(t, err)
	require.Equal(t, "30.00000000", summary["reserved"])
	_, err = db.Exec("UPDATE hj_supplier_withdrawals SET next_query_at=NOW() WHERE id=$1", w)
	require.NoError(t, err)
	found, err := s.ReconcileNext(ctx)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, 1, gateway.queries)
	require.Equal(t, 1, gateway.sends)
	summary, err = s.Summary(ctx, owner)
	require.NoError(t, err)
	require.Equal(t, "5.00000000", summary["available"])
	require.Equal(t, "30.00000000", summary["paid"])
	// Positive balance profit, zero/negative margin, subscription quota,
	// unknown cost, then a separate deferred accrual.
	platformCost := 4.0
	for i, price := range []float64{10, 4, 2} {
		c := cmd(fmt.Sprintf("profit-%d", i), price, consumer)
		c.AccountStatsCostUSD = &platformCost
		_, err = billing.Apply(ctx, c)
		require.NoError(t, err)
	}
	subID := insert("INSERT INTO user_subscriptions(user_id,group_id,starts_at,expires_at) VALUES($1,$2,NOW(),NOW()+INTERVAL '1 day')", consumer, group)
	sub := cmd("subscription", 0, consumer)
	sub.SubscriptionID = &subID
	sub.SubscriptionCost = 10
	sub.AccountStatsCostUSD = &platformCost
	_, err = billing.Apply(ctx, sub)
	require.NoError(t, err)
	var supplierAmount, platformAmount string
	require.NoError(t, db.QueryRow("SELECT amount::text,platform_share::text FROM hj_supplier_earnings WHERE request_id='subscription'").Scan(&supplierAmount, &platformAmount))
	require.Equal(t, "4.20000000", supplierAmount)
	require.Equal(t, "1.80000000", platformAmount)
	unknown := cmd("missing-cost", 1, consumer)
	unknown.AccountStatsCostUSD = nil
	_, err = billing.Apply(ctx, unknown)
	require.NoError(t, err)
	summary, err = s.Summary(ctx, owner)
	require.NoError(t, err)
	require.Equal(t, "13.40000000", summary["available"])
	settings, err = s.Settings(ctx)
	require.NoError(t, err)
	settings.HoldDays = 7
	settings.FeeMode = "fixed"
	settings.FeeValue = "2"
	settings.Exchange = "7"
	require.NoError(t, s.SaveSettings(ctx, actor, settings))
	_, err = billing.Apply(ctx, cmd("hold", 10, consumer))
	require.NoError(t, err)
	summary, err = s.Summary(ctx, owner)
	require.NoError(t, err)
	require.Equal(t, "7.00000000", summary["holding"])
	q, err = s.Quote(ctx, "10")
	require.NoError(t, err)
	require.Equal(t, int64(6800), q.NetCents)
	require.NoError(t, s.BindWechat(ctx, owner, "wxapp", "wx-fixture-only"))
	bound, err := s.WechatBound(ctx, owner, "wxapp")
	require.NoError(t, err)
	require.True(t, bound)
	s.WithGateways(map[string]supplier.Gateway{"wechat": gateway})
	wxID, err := s.Withdraw(ctx, owner, supplier.WithdrawalRequest{Amount: "10", Channel: "wechat", UseBound: true, Name: "test", Revision: q.Revision, NetCents: q.NetCents, OperationID: "wx-bound"})
	require.NoError(t, err)
	require.NoError(t, s.UnbindWechat(ctx, owner))
	bound, err = s.WechatBound(ctx, owner, "wxapp")
	require.NoError(t, err)
	require.False(t, bound)
	details, err := s.PayoutDetails(ctx, actor, wxID)
	require.NoError(t, err)
	require.Contains(t, details, "wx-fixture-only")
	require.ErrorIs(t, s.ChangeWithdrawal(ctx, consumer, wxID, "cancel", "", false), supplier.ErrNotFound)
	require.NoError(t, s.ChangeWithdrawal(ctx, owner, wxID, "cancel", "", false))
	wxID, err = s.Withdraw(ctx, owner, supplier.WithdrawalRequest{Amount: "10", Channel: "wechat", Payee: "manual-openid", Name: "test", Revision: q.Revision, NetCents: q.NetCents, OperationID: "wx-manual"})
	require.NoError(t, err)
	require.NoError(t, s.ChangeWithdrawal(ctx, actor, wxID, "reject", "rejected", true))
	hold := &service.BatchImageBalanceHoldCommand{RequestID: "batch-hold", BatchID: "test-images", UserID: consumer, APIKeyID: 99, HoldAmount: 10}
	_, err = billing.ReserveBatchImageBalance(ctx, hold)
	require.NoError(t, err)
	b := cmd("batch-capture", 10, consumer)
	b.ImageCount = 2
	b.AccountStatsCostUSD = &platformCost
	capture := &service.BatchImageBalanceHoldCommand{RequestID: b.RequestID, BatchID: hold.BatchID, UserID: consumer, APIKeyID: 99, HoldAmount: 10, ActualAmount: 10, SettledUsage: b}
	captured, err := billing.CaptureBatchImageBalance(ctx, capture)
	require.NoError(t, err)
	require.True(t, captured.Applied)
	again, err := billing.CaptureBatchImageBalance(ctx, capture)
	require.NoError(t, err)
	require.False(t, again.Applied)
	var imageCount int
	require.NoError(t, db.QueryRow("SELECT image_count,amount::text FROM hj_supplier_earnings WHERE request_id='batch-capture'").Scan(&imageCount, &supplierAmount))
	require.Equal(t, 2, imageCount)
	require.Equal(t, "4.20000000", supplierAmount)
	var noHold int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM hj_supplier_earnings WHERE request_id='batch-hold'").Scan(&noHold))
	require.Zero(t, noHold)
	require.NoError(t, s.ChangeAccountState(ctx, owner, id, "pause", false))
	require.NoError(t, s.ChangeAccountState(ctx, owner, id, "resume", false))
	require.NoError(t, s.ChangeAccountState(ctx, actor, id, "pause", true))
	require.ErrorIs(t, s.ChangeAccountState(ctx, owner, id, "resume", false), supplier.ErrConflict)
	require.NoError(t, s.ChangeAccountState(ctx, owner, id, "retire", false))
	var removed bool
	require.NoError(t, db.QueryRow("SELECT deleted_at IS NOT NULL AND credentials='{}'::jsonb FROM accounts WHERE id=$1", native).Scan(&removed))
	require.True(t, removed)
	probe := &fakeProbe{db: db, t: t, result: "success"}
	s.WithProbe(probe)
	submit := func(key, expectedState, expectedResult string) int64 {
		t.Helper()
		req.OperationID = key
		req.Credentials = map[string]any{"api_key": "test-only-" + key}
		hid, e := s.Submit(ctx, owner, req)
		require.NoError(t, e)
		var state, outcome string
		require.NoError(t, db.QueryRow("SELECT state,check_result FROM hj_supplier_accounts WHERE id=$1", hid).Scan(&state, &outcome))
		require.Equal(t, expectedResult, outcome)
		require.Equal(t, expectedState, state)
		return hid
	}
	submit("unconfigured", "pending", "unconfigured")
	require.Zero(t, probe.calls)
	rule := supplier.Rule{Enabled: true, Platform: "anthropic", Terms: review}
	require.ErrorIs(t, s.SaveRule(ctx, actor, rule), supplier.ErrInvalid)
	rule.Platform = "openai"
	rule.Terms.ShareBPS = 9999
	require.NoError(t, s.SaveRule(ctx, actor, rule))
	autoID := submit("auto-success", "active", "passed")
	require.Equal(t, 1, probe.calls)
	var writtenRate int
	require.NoError(t, db.QueryRow("SELECT share_bps FROM hj_supplier_accounts WHERE id=$1", autoID).Scan(&writtenRate))
	require.Equal(t, 7000, writtenRate)
	_, err = s.Submit(ctx, owner, req)
	require.NoError(t, err)
	require.Equal(t, 1, probe.calls)
	probe.result = "failed"
	failedID := submit("auto-failure", "pending", "failed")
	require.Equal(t, 2, probe.calls)
	require.NoError(t, s.ReviewAccount(ctx, actor, failedID, review))
	var count int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM accounts WHERE name='supplier-check'").Scan(&count))
	require.Zero(t, count)
}
