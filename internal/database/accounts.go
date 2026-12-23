package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sqlwarden/internal/pagination"
	"github.com/uptrace/bun"
)

// Account is a user account. A nil Password means that the account has no
// password credential.
type Account struct {
	ID        int64     `bun:",pk,autoincrement"      json:"id"`
	Email     string    `bun:",notnull,unique"        json:"email"`
	Name      string    `bun:",notnull"               json:"name"`
	Password  *string   `bun:",nullzero"              json:"-"`
	IsActive  bool      `bun:",notnull,default:true"  json:"is_active"`
	CreatedAt time.Time `bun:",notnull"               json:"created_at"`
	UpdatedAt time.Time `bun:",notnull"               json:"updated_at"`
}

// ListAccountsParams filters, sorts and pages an account list. A positive
// ExcludeOrgID leaves out members of that organization, and Search matches part
// of the name or email. Unknown Sort or Order values fall back to newest first.
type ListAccountsParams struct {
	ExcludeOrgID int64
	Search       string
	Sort         string
	Order        string
	Page         int
	PageSize     int
}

// InsertAccount creates an active account. The password must already be hashed;
// nil creates an account that cannot sign in with a password.
func (db *DB) InsertAccount(ctx context.Context, email, name string, password *string) (Account, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return db.InsertAccountWithExecutor(ctx, db.DB, email, name, password)
}

// InsertAccountWithExecutor inserts an account using exec for transaction composition.
func (db *DB) InsertAccountWithExecutor(ctx context.Context, exec bun.IDB, email, name string, password *string) (Account, error) {
	account := Account{
		Email:     email,
		Name:      name,
		Password:  password,
		IsActive:  true,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	_, err := exec.NewInsert().Model(&account).Returning("id").Exec(ctx)
	if err != nil {
		return Account{}, err
	}
	return account, nil
}

// GetAccount returns the account with the given id, or false when it does not
// exist.
func (db *DB) GetAccount(ctx context.Context, id int64) (Account, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var account Account
	err := db.NewSelect().Model(&account).Where("id = ?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, false, nil
	}
	if err != nil {
		return Account{}, false, err
	}
	return account, true, nil
}

// GetAccountByEmail returns the account with the given email, compared without
// regard to case, or false when none matches.
func (db *DB) GetAccountByEmail(ctx context.Context, email string) (Account, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var account Account
	err := db.NewSelect().Model(&account).Where("LOWER(email) = LOWER(?)", email).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, false, nil
	}
	if err != nil {
		return Account{}, false, err
	}
	return account, true, nil
}

// ListAccountsPage returns one page of the accounts that match params.
func (db *DB) ListAccountsPage(ctx context.Context, params ListAccountsParams) (pagination.Page[Account], error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	params = normalizeAccountListParams(params)

	var accounts []Account
	query := db.NewSelect().Model(&accounts)
	if params.ExcludeOrgID > 0 {
		query = query.Where(`
NOT EXISTS (
	SELECT 1
	FROM org_members AS om
	WHERE om.org_id = ? AND om.account_id = account.id
)`, params.ExcludeOrgID)
	}
	if params.Search != "" {
		search := "%" + strings.ToLower(params.Search) + "%"
		query = query.Where("(LOWER(email) LIKE ? OR LOWER(name) LIKE ?)", search, search)
	}
	direction := sqlSortDirection(params.Order)
	err := query.OrderExpr(fmt.Sprintf("%s %s, id %s", accountSortColumn(params.Sort), direction, direction)).Scan(ctx)
	if err != nil {
		return pagination.Page[Account]{}, err
	}
	return pagination.PaginateItems(accounts, params.Page, params.PageSize), nil
}

// UpdateAccountPassword stores a hashed password. It leaves existing sign-in
// sessions alone; ChangeAccountPassword also ends them.
func (db *DB) UpdateAccountPassword(ctx context.Context, id int64, hashedPassword string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	_, err := db.NewUpdate().
		Model((*Account)(nil)).
		Set("password = ?", hashedPassword).
		Set("updated_at = ?", time.Now()).
		Where("id = ?", id).
		Exec(ctx)
	return err
}

// UpdateAccountName renames the account and returns the updated row. A missing
// account is reported as sql.ErrNoRows.
func (db *DB) UpdateAccountName(ctx context.Context, id int64, name string) (Account, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var account Account
	err := db.NewUpdate().
		Model(&account).
		Set("name = ?", name).
		Set("updated_at = ?", time.Now()).
		Where("id = ?", id).
		Returning("*").
		Scan(ctx)
	if err != nil {
		return Account{}, err
	}
	return account, nil
}

// DeactivateAccount marks the account inactive and revokes its sign-in sessions
// and refresh tokens in one transaction. The account and its memberships
// remain.
func (db *DB) DeactivateAccount(ctx context.Context, id int64) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		now := time.Now()
		_, err := tx.NewUpdate().
			Model((*Account)(nil)).
			Set("is_active = ?", false).
			Set("updated_at = ?", now).
			Where("id = ?", id).
			Exec(ctx)
		if err != nil {
			return err
		}
		_, err = tx.NewUpdate().
			Model((*AuthSession)(nil)).
			Set("revoked_at = ?", now).
			Set("revocation_reason = ?", "account_deactivated").
			Where("account_id = ? AND revoked_at IS NULL", id).
			Exec(ctx)
		if err != nil {
			return err
		}
		_, err = tx.NewUpdate().
			Model((*RefreshToken)(nil)).
			Set("revoked_at = ?", now).
			Where("account_id = ? AND revoked_at IS NULL", id).
			Exec(ctx)
		return err
	})
}

func normalizeAccountListParams(params ListAccountsParams) ListAccountsParams {
	switch params.Sort {
	case "id", "email", "name", "created_at":
	default:
		params.Sort = "created_at"
	}
	switch params.Order {
	case "asc", "desc":
	default:
		params.Order = "desc"
	}
	params.Search = strings.TrimSpace(params.Search)
	if params.Page < 1 {
		params.Page = 1
	}
	if params.PageSize < 1 {
		params.PageSize = 25
	}
	return params
}

func accountSortColumn(sort string) string {
	switch sort {
	case "id":
		return "id"
	case "email":
		return "email"
	case "name":
		return "name"
	default:
		return "created_at"
	}
}
