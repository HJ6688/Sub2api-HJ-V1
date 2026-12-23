package supplier

import (
	"context"
	"database/sql"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ReserveGift links just the promotional part of a native image reservation to
// its batch. Customer funds have already moved under the same users row lock.
func ReserveGift(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO hj_supplier_gift_holds(user_id,batch_id,hold_amount,gift)
        SELECT user_id,$2,$3,debit_gift FROM hj_supplier_gifts
        WHERE user_id=$1 AND debit_tx=txid_current() AND debit_gift>0`, cmd.UserID, cmd.BatchID, cmd.HoldAmount)
	return err
}

// FinishGift returns unused gift credit and makes only the captured part
// visible to Accrue. A release passes zero. Native dedup protects retries.
func FinishGift(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand, captured float64) error {
	_, err := tx.ExecContext(ctx, `WITH held AS (
        DELETE FROM hj_supplier_gift_holds WHERE user_id=$1 AND batch_id=$2
        RETURNING user_id,gift,round(gift * LEAST(hold_amount,$3::numeric)/hold_amount,8) used_gift)
        UPDATE hj_supplier_gifts g SET
            available=LEAST(GREATEST(u.balance,0),g.available+h.gift-h.used_gift),
            debit_tx=txid_current(),debit_gift=h.used_gift
        FROM held h JOIN users u ON u.id=h.user_id WHERE g.user_id=h.user_id`, cmd.UserID, cmd.BatchID, captured)
	return err
}
