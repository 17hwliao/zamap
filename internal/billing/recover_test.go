package billing

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestRecoverContinuesAfterPoisonRecord(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT request_id FROM billing_requests WHERE state='held' AND updated_at<UTC_TIMESTAMP(6)-INTERVAL 5 MINUTE ORDER BY updated_at,request_id LIMIT 100")).
		WillReturnRows(sqlmock.NewRows([]string{"request_id"}).AddRow("poison").AddRow("healthy"))

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT tenant_id,currency,model,price_version,state,reserved_nano FROM billing_requests WHERE request_id=? FOR UPDATE")).
		WithArgs("poison").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT tenant_id,currency,model,price_version,state,reserved_nano FROM billing_requests WHERE request_id=? FOR UPDATE")).
		WithArgs("healthy").
		WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "currency", "model", "price_version", "state", "reserved_nano"}).
			AddRow("tenant-a", "CNY", "model-a", "v1", "settled", 0))
	mock.ExpectCommit()

	store := &Store{DB: db}
	err = store.Recover(context.Background())
	if err == nil || !strings.Contains(err.Error(), "poison") {
		t.Fatalf("Recover error = %v, want poison record reported", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
