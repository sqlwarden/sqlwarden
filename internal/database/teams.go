package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/pagination"
	"github.com/uptrace/bun"
)

// Team is a group of organization members that can receive roles and workspace
// membership together.
type Team struct {
	ID        int64     `bun:",pk,autoincrement" json:"id"`
	OrgID     int64     `bun:",notnull"          json:"org_id"`
	Slug      string    `bun:",notnull"          json:"slug"`
	Name      string    `bun:",notnull"          json:"name"`
	CreatedAt time.Time `bun:",notnull"          json:"created_at"`
	UpdatedAt time.Time `bun:",notnull"          json:"updated_at"`
}

// TeamMember is an account's membership in a team.
type TeamMember struct {
	TeamID    int64     `bun:",pk"      json:"team_id"`
	AccountID int64     `bun:",pk"      json:"account_id"`
	CreatedAt time.Time `bun:",notnull" json:"created_at"`
}

// TeamMemberListItem is a team member with account details.
type TeamMemberListItem struct {
	TeamID    int64     `json:"team_id"`
	AccountID int64     `json:"account_id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// ListTeamMembersParams sorts and pages the members of a team. Unknown Sort or
// Order values fall back to the order in which members joined.
type ListTeamMembersParams struct {
	TeamID   int64
	Sort     string
	Order    string
	Page     int
	PageSize int
}

// ListTeamsParams filters, sorts and pages the teams of an organization. Search
// matches part of the name or slug and Slug all of it. Unknown Sort or Order
// values fall back to name order.
type ListTeamsParams struct {
	OrgID    int64
	Search   string
	Slug     string
	Sort     string
	Order    string
	Page     int
	PageSize int
}

// InsertTeam creates a team without members.
func (db *DB) InsertTeam(ctx context.Context, orgID int64, slug, name string) (Team, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	team := Team{OrgID: orgID, Slug: slug, Name: name, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	_, err := db.NewInsert().Model(&team).Returning("id").Exec(ctx)
	if err != nil {
		return Team{}, err
	}
	return team, nil
}

// GetTeam returns the organization's team with the given slug, or false when it
// does not exist.
func (db *DB) GetTeam(ctx context.Context, orgID int64, slug string) (Team, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var team Team
	err := db.NewSelect().Model(&team).Where("org_id = ? AND slug = ?", orgID, slug).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Team{}, false, nil
	}
	if err != nil {
		return Team{}, false, err
	}
	return team, true, nil
}

// GetTeamByID returns the team in any organization, or false when it does not
// exist. Callers must check that OrgID is the expected one.
func (db *DB) GetTeamByID(ctx context.Context, id int64) (Team, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var team Team
	err := db.NewSelect().Model(&team).Where("id = ?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Team{}, false, nil
	}
	if err != nil {
		return Team{}, false, err
	}
	return team, true, nil
}

// ListTeamsPage returns one page of the teams that match params.
func (db *DB) ListTeamsPage(ctx context.Context, params ListTeamsParams) (pagination.Page[Team], error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	params = normalizeTeamListParams(params)

	query := db.NewSelect().Model((*Team)(nil)).Where("org_id = ?", params.OrgID)
	if params.Search != "" {
		search := "%" + strings.ToLower(params.Search) + "%"
		query = query.Where("(LOWER(name) LIKE ? OR LOWER(slug) LIKE ?)", search, search)
	}
	if params.Slug != "" {
		query = query.Where("slug = ?", params.Slug)
	}

	var teams []Team
	direction := sqlSortDirection(params.Order)
	err := query.OrderExpr(fmt.Sprintf("%s %s, id %s", teamSortColumn(params.Sort), direction, direction)).Scan(ctx, &teams)
	if err != nil {
		return pagination.Page[Team]{}, err
	}
	return pagination.PaginateItems(teams, params.Page, params.PageSize), nil
}

// DeleteTeam deletes the team and its role bindings in one transaction. Nothing
// happens unless the team belongs to the organization. It returns a
// PrivilegedChangeError instead of deleting a team whose roles grant
// owner-level permissions that actor does not hold.
func (db *DB) DeleteTeam(ctx context.Context, id, orgID int64, actor AccessActor) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := db.lockOrgOwners(ctx, tx, orgID); err != nil {
			return err
		}
		// Writing the team row first takes its row lock, so a concurrent
		// GrantRoleChecked either commits before the bindings below are read
		// and deleted or sees the team gone.
		res, err := tx.NewUpdate().Model((*Team)(nil)).Set("updated_at = ?", time.Now()).
			Where("id = ? AND org_id = ?", id, orgID).Exec(ctx)
		if found, err := updatedOne(res, err); err != nil || !found {
			return err
		}
		// Before the delete, because the actor may hold the permissions only
		// through this team.
		taken, err := db.teamPrivileged(ctx, tx, orgID, id)
		if err != nil {
			return err
		}
		if err := db.requirePrivileged(ctx, tx, orgID, actor, taken); err != nil {
			return err
		}
		if _, err := tx.NewDelete().Model((*Team)(nil)).Where("id = ? AND org_id = ?", id, orgID).Exec(ctx); err != nil {
			return err
		}
		_, err = tx.NewDelete().
			Model((*RoleBinding)(nil)).
			Where("org_id = ? AND subject_type = ? AND subject_id = ?", orgID, "team", id).
			Exec(ctx)
		return err
	})
}

// UpdateTeam renames the team and returns the saved row. It returns false when
// the organization has no such team.
func (db *DB) UpdateTeam(ctx context.Context, id, orgID int64, name string) (Team, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var updated Team
	res, err := db.NewUpdate().Model(&updated).
		Set("name = ?", name).
		Set("updated_at = ?", time.Now()).
		Where("id = ? AND org_id = ?", id, orgID).
		Returning("*").
		Exec(ctx)
	found, err := updatedOne(res, err)
	if err != nil || !found {
		return Team{}, false, err
	}
	return updated, true, nil
}

// AddTeamMember adds an account to the team. It fails when the account is
// already a member and does not check organization membership. It returns
// ErrOwnerLevelCustomRole instead of adding an account to a team with a custom
// role that grants owner-level permissions.
func (db *DB) AddTeamMember(ctx context.Context, teamID, accountID int64) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	member := TeamMember{TeamID: teamID, AccountID: accountID, CreatedAt: time.Now()}
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewInsert().Model(&member).Exec(ctx); err != nil {
			return err
		}
		// No lock: a team cannot be given such a role, and a role cannot gain
		// such a permission, so no concurrent change can make this true.
		ownerLevel, err := tx.NewSelect().Model((*RoleBinding)(nil)).
			Join("JOIN roles AS role ON role.id = role_binding.role_id").
			Where("role_binding.subject_type = ? AND role_binding.subject_id = ?", access.SubjectTypeTeam, teamID).
			Where("(role_binding.expires_at IS NULL OR role_binding.expires_at > ?)", time.Now()).
			Where("NOT (?)", roleIsAssignable()).
			Exists(ctx)
		if err != nil {
			return err
		}
		if ownerLevel {
			return ErrOwnerLevelCustomRole
		}
		return nil
	})
}

// RemoveTeamMember removes the account from the organization's team and reports
// whether a membership existed. It returns a PrivilegedChangeError instead of
// taking owner-level permissions that actor does not hold from someone else.
func (db *DB) RemoveTeamMember(ctx context.Context, orgID, teamID, accountID int64, actor AccessActor) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	removed := false
	err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := db.lockOrgOwners(ctx, tx, orgID); err != nil {
			return err
		}
		res, err := tx.NewDelete().Model((*TeamMember)(nil)).
			Where("account_id = ?", accountID).
			Where("team_id IN (SELECT id FROM teams WHERE id = ? AND org_id = ?)", teamID, orgID).
			Exec(ctx)
		if err != nil {
			return err
		}
		if removed, err = rowsChanged(res); err != nil || !removed || actor.AccountID == accountID {
			return err
		}
		taken, err := db.teamPrivileged(ctx, tx, orgID, teamID)
		if err != nil {
			return err
		}
		return db.requirePrivileged(ctx, tx, orgID, actor, taken)
	})
	if err != nil {
		return false, err
	}
	return removed, nil
}

// ListTeamMemberAccountIDs returns the accounts in the team.
func (db *DB) ListTeamMemberAccountIDs(ctx context.Context, teamID int64) ([]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var ids []int64
	err := db.NewSelect().
		Model((*TeamMember)(nil)).
		Column("account_id").
		Where("team_id = ?", teamID).
		OrderExpr("account_id ASC").
		Scan(ctx, &ids)
	return ids, err
}

// ListTeamMembersPage returns one page of the team's members with account
// details.
func (db *DB) ListTeamMembersPage(ctx context.Context, params ListTeamMembersParams) (pagination.Page[TeamMemberListItem], error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	params = normalizeTeamMemberListParams(params)

	var members []TeamMemberListItem
	query := `
SELECT tm.team_id, tm.account_id, a.email, a.name, tm.created_at
FROM team_members AS tm
JOIN accounts AS a ON a.id = tm.account_id
WHERE tm.team_id = ?
ORDER BY ` + teamMemberOrderExpr(params)
	err := db.NewRaw(query, params.TeamID).Scan(ctx, &members)
	if err != nil {
		return pagination.Page[TeamMemberListItem]{}, err
	}
	return pagination.PaginateItems(members, params.Page, params.PageSize), nil
}

// ListAccountTeamsPage returns one page of the teams of params.OrgID the
// account belongs to and that match params.
func (db *DB) ListAccountTeamsPage(ctx context.Context, params ListTeamsParams, accountID int64) (pagination.Page[Team], error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	params = normalizeTeamListParams(params)

	query := db.NewSelect().Model((*Team)(nil)).
		Join("JOIN team_members AS tm ON tm.team_id = team.id").
		Where("team.org_id = ? AND tm.account_id = ?", params.OrgID, accountID)
	if params.Search != "" {
		search := "%" + strings.ToLower(params.Search) + "%"
		query = query.Where("(LOWER(team.name) LIKE ? OR LOWER(team.slug) LIKE ?)", search, search)
	}
	if params.Slug != "" {
		query = query.Where("team.slug = ?", params.Slug)
	}

	var teams []Team
	direction := sqlSortDirection(params.Order)
	err := query.OrderExpr(fmt.Sprintf("team.%s %s, team.id %s", teamSortColumn(params.Sort), direction, direction)).Scan(ctx, &teams)
	if err != nil {
		return pagination.Page[Team]{}, err
	}
	return pagination.PaginateItems(teams, params.Page, params.PageSize), nil
}

// GetAccountTeams returns every team of the organization the account belongs to
// in no particular order.
func (db *DB) GetAccountTeams(ctx context.Context, orgID, accountID int64) ([]Team, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	var teams []Team
	err := db.NewSelect().Model(&teams).
		Join("JOIN team_members AS tm ON tm.team_id = team.id").
		Where("team.org_id = ? AND tm.account_id = ?", orgID, accountID).
		Scan(ctx)
	return teams, err
}

func normalizeTeamListParams(params ListTeamsParams) ListTeamsParams {
	if params.Sort == "" {
		params.Sort = "name"
	}
	switch params.Sort {
	case "name", "created_at":
	default:
		params.Sort = "name"
	}
	switch params.Order {
	case "asc", "desc":
	default:
		params.Order = "asc"
	}
	params.Search = strings.TrimSpace(params.Search)
	params.Slug = strings.TrimSpace(params.Slug)
	if params.Page < 1 {
		params.Page = 1
	}
	if params.PageSize < 1 {
		params.PageSize = 25
	}
	return params
}

func teamSortColumn(sort string) string {
	switch sort {
	case "created_at":
		return "created_at"
	default:
		return "name"
	}
}

func normalizeTeamMemberListParams(params ListTeamMembersParams) ListTeamMembersParams {
	switch params.Sort {
	case "account_id", "created_at":
	default:
		params.Sort = "created_at"
	}
	switch params.Order {
	case "desc":
		params.Order = "desc"
	default:
		params.Order = "asc"
	}
	if params.Page < 1 {
		params.Page = 1
	}
	if params.PageSize < 1 {
		params.PageSize = 25
	}
	return params
}

func teamMemberOrderExpr(params ListTeamMembersParams) string {
	direction := sqlSortDirection(params.Order)
	switch params.Sort {
	case "account_id":
		return "tm.account_id " + direction + ", tm.created_at " + direction
	default:
		return "tm.created_at " + direction + ", tm.account_id " + direction
	}
}
