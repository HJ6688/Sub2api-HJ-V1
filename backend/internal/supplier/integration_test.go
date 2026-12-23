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
		id := insert("INSERT INTO users(email,password_hash) VALUES($1,'test-only')", name+"@example.invalid")
		_, e := db.Exec("UPDATE users SET balance=100,total_recharged=100 WHERE id=$1", id)
		require.NoError(t, e)
		return id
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
	require.NoError(t, s.SaveModelCost(ctx, actor, supplier.ModelCostRule{Platform: "openai", Model: "test", Mode: "native"}))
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
	t.Run("gift sources and pro rata spending", func(t *testing.T) {
		buyer := insert("INSERT INTO users(email,password_hash,balance) VALUES('bonus@example.invalid','test-only',10)")
		credit := func(query string, args ...any) {
			t.Helper()
			_, e := db.Exec(query, args...)
			require.NoError(t, e)
		}
		assertGift := func(want string) {
			t.Helper()
			var value string
			require.NoError(t, db.QueryRow("SELECT available::text FROM hj_supplier_gifts WHERE user_id=$1", buyer).Scan(&value))
			require.Equal(t, want, value)
		}
		check := func(request, gift, income, share string) {
			t.Helper()
			var a, b, c string
			require.NoError(t, db.QueryRow("SELECT gift_cost::text,eligible_income::text,amount::text FROM hj_supplier_earnings WHERE request_id=$1", request).Scan(&a, &b, &c))
			require.Equal(t, []string{gift, income, share}, []string{a, b, c})
		}
		assertGift("10.00000000")
		_, e := billing.Apply(ctx, cmd("signup-gift", 10, buyer))
		require.NoError(t, e)
		check("signup-gift", "10.00000000", "0.00000000", "0.00000000")
		credit("UPDATE users SET balance=balance+4 WHERE id=$1", buyer)
		credit("UPDATE users SET balance=balance+6,total_recharged=total_recharged+6 WHERE id=$1", buyer)
		promo := insert("INSERT INTO promo_codes(code,bonus_amount) VALUES('gift-code',6)")
		credit("INSERT INTO promo_code_usages(user_id,promo_code_id,bonus_amount) VALUES($1,$2,6)", buyer, promo)
		credit("INSERT INTO payment_orders(user_id,amount,pay_amount,bonus_amount,recharge_code,expires_at,paid_at) VALUES($1,40,30,10,'paid-test',now(),now())", buyer)
		code := insert("INSERT INTO redeem_codes(code,value) VALUES('paid-test',40)")
		credit("UPDATE redeem_codes SET used_by=$1,status='used' WHERE id=$2", buyer, code)
		credit("UPDATE users SET balance=balance+40,total_recharged=total_recharged+40 WHERE id=$1", buyer)
		assertGift("20.00000000")
		// A full-price code is not a gift. 20 out of 100 is promotional.
		credit("UPDATE users SET balance=balance+50,total_recharged=total_recharged+50 WHERE id=$1", buyer)
		first, second := cmd("mix-1", 10, buyer), cmd("mix-2", 20, buyer)
		_, e = billing.ApplyBatch(ctx, []*service.UsageBillingCommand{first, second})
		require.NoError(t, e)
		assertGift("14.00000000")
		check("mix-1", "2.00000000", "8.00000000", "5.60000000")
		check("mix-2", "4.00000000", "16.00000000", "11.20000000")
		res, e := billing.Apply(ctx, first)
		require.NoError(t, e)
		require.False(t, res.Applied)
		assertGift("14.00000000")
		img := &service.BatchImageBalanceHoldCommand{BatchID: "promo-images", UserID: buyer, APIKeyID: 99, HoldAmount: 20}
		img.RequestID = service.BatchImageHoldRequestID(img.BatchID)
		_, e = billing.ReserveBatchImageBalance(ctx, img)
		require.NoError(t, e)
		assertGift("10.00000000")
		img.RequestID = service.BatchImageCaptureRequestID(img.BatchID)
		img.ActualAmount = 10
		img.SettledUsage = cmd(img.RequestID, 10, buyer)
		// Force the final ledger insert to fail in this disposable DB. Neither
		// the native transfer nor the gift release or claim may survive it.
		credit("ALTER TABLE hj_supplier_earnings ADD CONSTRAINT test_block_gift CHECK (gift_cost = 0) NOT VALID")
		_, e = billing.CaptureBatchImageBalance(ctx, img)
		require.ErrorContains(t, e, "test_block_gift")
		var intact bool
		require.NoError(t, db.QueryRow(`SELECT u.balance=50 AND u.frozen_balance=20 AND h.gift=4
            FROM users u JOIN hj_supplier_gift_holds h ON h.user_id=u.id
            WHERE u.id=$1 AND h.batch_id=$2`, buyer, img.BatchID).Scan(&intact))
		require.True(t, intact)
		assertGift("10.00000000")
		credit("ALTER TABLE hj_supplier_earnings DROP CONSTRAINT test_block_gift")
		_, e = billing.CaptureBatchImageBalance(ctx, img)
		require.NoError(t, e)
		check(img.RequestID, "2.00000000", "8.00000000", "5.60000000")
		assertGift("12.00000000")
		img = &service.BatchImageBalanceHoldCommand{BatchID: "promo-cancel", UserID: buyer, APIKeyID: 99, HoldAmount: 10}
		img.RequestID = service.BatchImageHoldRequestID(img.BatchID)
		_, e = billing.ReserveBatchImageBalance(ctx, img)
		require.NoError(t, e)
		assertGift("10.00000000")
		img.RequestID = service.BatchImageReleaseRequestID(img.BatchID)
		_, e = billing.ReleaseBatchImageBalance(ctx, img)
		require.NoError(t, e)
		assertGift("12.00000000")
		policy, e := s.Settings(ctx)
		require.NoError(t, e)
		policy.GiftPercent = "101"
		require.ErrorIs(t, s.SaveSettings(ctx, actor, policy), supplier.ErrInvalid)
		policy.GiftPercent = "20"
		require.NoError(t, s.SaveSettings(ctx, actor, policy))
		_, e = billing.Apply(ctx, cmd("mix-3", 10, buyer))
		require.NoError(t, e)
		check("mix-3", "2.00000000", "8.40000000", "5.88000000")
		check("mix-1", "2.00000000", "8.00000000", "5.60000000")
	})
	t.Run("model cost versions", func(t *testing.T) {
		customer := newUser("model-cost")
		// Fixtures with the pre-hj006 columns only must not inherit a later override.
		_, e := db.Exec(`INSERT INTO hj_supplier_earnings
          (supplier_id,hosting_id,account_id,request_id,api_key_id,model,input_tokens,output_tokens,cache_tokens,image_count,
           balance_cost,subscription_cost,collected_cost,share_bps,subscription_share_bps,amount,available_at,basis,platform_cost,profit,platform_share)
          VALUES ($1,$2,$3,'old-profit',99,'mixed',0,0,0,0,10,0,10,7000,7000,4.2,NOW(),'profit_v1',4,6,1.8),
                 ($1,$2,$3,'old-legacy',99,'mixed',0,0,0,0,10,0,10,5000,5000,5,NOW(),'legacy',NULL,NULL,NULL)`, owner, id, native)
		require.NoError(t, e)
		order := func(request, model string) *service.UsageBillingCommand {
			c := cmd(request, 10, customer)
			c.Model = model
			c.AccountStatsCostUSD = nil
			return c
		}
		expect := func(request, cost, want, platform string) {
			t.Helper()
			var gotCost, got, gotPlatform string
			require.NoError(t, db.QueryRow(`SELECT round(platform_cost,8)::text,amount::text,round(platform_share,8)::text
                FROM hj_supplier_earnings WHERE request_id=$1`, request).Scan(&gotCost, &got, &gotPlatform))
			require.Equal(t, []string{cost, want, platform}, []string{gotCost, got, gotPlatform}, request)
		}
		rule := supplier.ModelCostRule{Platform: "openai", Model: "mixed", Mode: "operating", Method: "usage",
			InputPerMillion: "2", OutputPerMillion: "4", ImageEach: "0.25", CacheReadPerMillion: "1", CacheWritePerMillion: "2"}
		require.NoError(t, s.SaveModelCost(ctx, actor, rule))
		require.ErrorIs(t, s.SaveModelCost(ctx, actor, rule), supplier.ErrConflict)
		other := rule
		other.Platform = "gemini"
		other.Model = "new-model"
		require.NoError(t, s.SaveModelCost(ctx, actor, other))
		rules, e := s.ModelCosts(ctx)
		require.NoError(t, e)
		require.Len(t, rules, 3)
		require.Equal(t, "2.00000000", rules[1]["input_per_million"])
		version := func() int64 {
			var rid int64
			require.NoError(t, db.QueryRow("SELECT id FROM hj_supplier_model_costs WHERE active AND model='mixed' AND platform='openai'").Scan(&rid))
			return rid
		}
		rule.ID = version()
		originalID := rule.ID
		usage := order("mixed-usage", "mixed")
		usage.InputTokens, usage.OutputTokens = 100000, 50000
		usage.CacheReadTokens, usage.CacheCreationTokens, usage.ImageCount = 50000, 25000, 2
		// 0.20 input + 0.20 output + 0.05 read + 0.05 write + 0.50 images.
		gross := order("no-override", "new-model")
		nativeOrder := order("explicit-native", "test")
		nativeOrder.AccountStatsCostUSD = &platformCost
		batch, e := billing.ApplyBatch(ctx, []*service.UsageBillingCommand{usage, gross, nativeOrder})
		require.NoError(t, e)
		for _, result := range batch {
			require.NoError(t, result.Err)
			require.True(t, result.Result.Applied)
		}
		expect("mixed-usage", "1.00000000", "6.30000000", "2.70000000")
		expect("no-override", "0.00000000", "7.00000000", "3.00000000")
		expect("explicit-native", "4.00000000", "4.20000000", "1.80000000")
		var balance string
		require.NoError(t, db.QueryRow("SELECT round(balance,8)::text FROM users WHERE id=$1", customer).Scan(&balance))
		require.Equal(t, "70.00000000", balance)
		rule.ImagePolicy = "images_only"
		require.NoError(t, s.SaveModelCost(ctx, actor, rule))
		rule.ID = version()
		imageUser := newUser("image-policy")
		imageOrder := *usage
		imageOrder.UserID, imageOrder.RequestID = imageUser, "image-policy"
		_, e = billing.Apply(ctx, &imageOrder)
		require.NoError(t, e)
		expect("image-policy", "0.50000000", "6.65000000", "2.85000000")
		tokenOrder := *usage
		tokenOrder.UserID, tokenOrder.RequestID, tokenOrder.ImageCount = imageUser, "token-policy", 0
		_, e = billing.Apply(ctx, &tokenOrder)
		require.NoError(t, e)
		expect("token-policy", "0.50000000", "6.65000000", "2.85000000")
		expect("mixed-usage", "1.00000000", "6.30000000", "2.70000000")
		rule.Method, rule.Value = "fixed", "12"
		require.NoError(t, s.SaveModelCost(ctx, actor, rule))
		require.ErrorIs(t, s.SaveModelCost(ctx, actor, rule), supplier.ErrConflict)
		_, e = billing.Apply(ctx, order("fixed-loss", "mixed"))
		require.NoError(t, e)
		expect("fixed-loss", "12.00000000", "0.00000000", "-2.00000000")
		rule.ID, rule.Method, rule.Value = version(), "percent", "10"
		require.NoError(t, s.SaveModelCost(ctx, actor, rule))
		quota := order("quota-operation", "mixed")
		quota.UserID, quota.SubscriptionID, quota.BalanceCost, quota.SubscriptionCost = consumer, &subID, 0, 10
		_, e = billing.Apply(ctx, quota)
		require.NoError(t, e)
		expect("quota-operation", "1.00000000", "6.30000000", "2.70000000")
		rule.ID, rule.Mode = version(), "gross"
		require.NoError(t, s.SaveModelCost(ctx, actor, rule))
		explicit := order("explicit-gross", "mixed")
		explicit.AccountStatsCostUSD = &platformCost
		_, e = billing.Apply(ctx, explicit)
		require.NoError(t, e)
		expect("explicit-gross", "0.00000000", "7.00000000", "3.00000000")
		rule.ID, rule.Mode = version(), "default"
		require.NoError(t, s.SaveModelCost(ctx, actor, rule))
		require.ErrorIs(t, s.SaveModelCost(ctx, actor, rule), supplier.ErrConflict)
		// A retry after a change cannot move earnings to another rule.
		replay, e := billing.Apply(ctx, usage)
		require.NoError(t, e)
		require.False(t, replay.Applied)
		expect("mixed-usage", "1.00000000", "6.30000000", "2.70000000")
		debt := order("reset-to-default", "mixed")
		debt.BalanceCost = 60
		_, e = billing.Apply(ctx, debt)
		require.NoError(t, e)
		expect("reset-to-default", "0.00000000", "35.00000000", "15.00000000")
		ledger, e := s.Earnings(ctx, owner, false, 100, 0)
		require.NoError(t, e)
		require.Equal(t, "gross", ledger[0]["cost_mode"])
		require.Nil(t, ledger[0]["cost_rule_id"])
		require.Equal(t, "uncollected_debt", ledger[0]["exclusion"])
		found := false
		oldRows := 0
		for _, entry := range ledger {
			switch entry["basis"] {
			case "profit_v1":
				oldRows++
				require.Equal(t, "native", entry["cost_mode"])
				require.Nil(t, entry["cost_rule_id"])
				require.Equal(t, "4.20000000", entry["amount"])
			case "legacy":
				oldRows++
				require.Equal(t, "legacy", entry["cost_mode"])
				require.Equal(t, "5.00000000", entry["amount"])
			}
			if entry["cost_rule_id"] == float64(originalID) {
				found = true
				require.Equal(t, "operating", entry["cost_mode"])
				require.Equal(t, "usage", entry["cost_method"])
				require.Equal(t, "add", entry["image_policy"])
				require.Equal(t, float64(75000), entry["cache_tokens"])
				require.Equal(t, float64(50000), entry["cache_read_tokens"])
				require.Equal(t, float64(25000), entry["cache_write_tokens"])
			}
		}
		require.True(t, found)
		require.Equal(t, 2, oldRows)
	})
	t.Run("site and supplier caps", func(t *testing.T) {
		policy, e := s.Settings(ctx)
		require.NoError(t, e)
		limits := supplier.ContributionLimits{"day_amount": "10", "month_amount": "100", "day_requests": "5", "month_requests": "40", "day_tokens": "8000", "month_tokens": "20000"}
		policy.Limits = limits
		require.NoError(t, s.SaveSettings(ctx, actor, policy))
		allowed := func(want bool) {
			t.Helper()
			account, e := ar.GetByID(ctx, native)
			require.NoError(t, e)
			require.Equal(t, want, account.IsSchedulable())
			require.Equal(t, want, account.IsCredentialUsableForShadow())
		}
		allowed(false)
		// Simulate an elapsed period, preserving every posted earning.
		_, e = db.Exec("UPDATE hj_supplier_period_usage SET day_end=now()-interval '1 day',month_end=now()-interval '1 day' WHERE hosting_id=$1", id)
		require.NoError(t, e)
		update := supplier.LimitUpdate{Revision: 1, Limits: supplier.ContributionLimits{"day_amount": "11"}}
		require.ErrorIs(t, s.SaveLimits(ctx, owner, id, update), supplier.ErrInvalid)
		update.Limits = supplier.ContributionLimits{"day_requests": "2", "month_tokens": "2400"}
		require.ErrorIs(t, s.SaveLimits(ctx, consumer, id, update), supplier.ErrConflict)
		require.NoError(t, s.SaveLimits(ctx, owner, id, update))
		require.ErrorIs(t, s.SaveLimits(ctx, owner, id, update), supplier.ErrConflict)
		allowed(true)
		user := newUser("limited")
		c1, c2 := cmd("limit-one", 2, user), cmd("limit-two", 2, user)
		_, e = billing.Apply(ctx, c1)
		require.NoError(t, e)
		_, e = billing.Apply(ctx, c1)
		require.NoError(t, e)
		allowed(true)
		_, e = billing.Apply(ctx, c2)
		require.NoError(t, e)
		allowed(false)
		var count, tokenCount int64
		var end, day, month time.Time
		readUsage := func() {
			t.Helper()
			require.NoError(t, db.QueryRow(`SELECT day_requests,month_tokens,day_end,month_end,
                to_timestamp((a.extra->>'hj_supplier_limit_until')::bigint)
                FROM hj_supplier_period_usage u JOIN hj_supplier_accounts h ON h.id=u.hosting_id JOIN accounts a ON a.id=h.account_id
                WHERE u.hosting_id=$1`, id).Scan(&count, &tokenCount, &day, &month, &end))
		}
		readUsage()
		require.EqualValues(t, 2, count)
		require.True(t, day.Equal(end))
		// In-flight requests still settle, extending the stop to month end.
		_, e = billing.Apply(ctx, cmd("limit-inflight", 3, user))
		require.NoError(t, e)
		readUsage()
		require.EqualValues(t, 2400, tokenCount)
		require.True(t, month.Equal(end))
		data, e := s.Accounts(ctx, owner, false, 10, 0)
		require.NoError(t, e)
		require.NotNil(t, data[0]["limited_until"])
		require.Contains(t, fmt.Sprint(data[0]["usage"]), "day_requests:3")
		update.Revision = 2
		update.Limits = supplier.ContributionLimits{}
		require.NoError(t, s.SaveLimits(ctx, owner, id, update))
		allowed(true)
		_, e = billing.Apply(ctx, cmd("limit-site", 3, user))
		require.NoError(t, e)
		allowed(false)
		require.NoError(t, s.ChangeAccountState(ctx, actor, id, "pause", true))
		policy, e = s.Settings(ctx)
		require.NoError(t, e)
		policy.Limits = supplier.ContributionLimits{}
		require.NoError(t, s.SaveSettings(ctx, actor, policy))
		allowed(false)
		require.ErrorIs(t, s.ChangeAccountState(ctx, owner, id, "resume", false), supplier.ErrConflict)
		require.NoError(t, s.ChangeAccountState(ctx, actor, id, "resume", true))
		allowed(true)
	})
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
