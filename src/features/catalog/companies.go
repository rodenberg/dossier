package catalog

import (
	"database/sql"
	"strings"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
)

// CompanyInput is the detail form of a company.
type CompanyInput struct {
	// ID is empty for a new company.
	ID   string `json:"id"`
	Name string `json:"name"`
	// OrgKey is the stable slug for links; empty derives it from the name
	// of a new company and keeps it on an existing one.
	OrgKey    string `json:"orgKey"`
	Color     string `json:"color"`
	IconID    string `json:"iconId"`
	IsDefault bool   `json:"isDefault"`
}

// ListCompanies returns the companies with their usage counts, archived
// ones last.
func (service *Service) ListCompanies() ([]domain.Company, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	return listCompanies(current.Catalog)
}

func listCompanies(executor catalogrows.Executor) ([]domain.Company, error) {
	rows, err := executor.Query(`SELECT c.id, c.org_key, c.name, c.color, COALESCE(c.icon_id, ''), c.is_default,
		c.archived_at IS NOT NULL, c.revision, (SELECT COUNT(*) FROM projects p WHERE p.company_id = c.id)
		FROM companies c ORDER BY c.archived_at IS NOT NULL, c.name_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	companies := []domain.Company{}
	for rows.Next() {
		var company domain.Company
		if err := rows.Scan(&company.ID, &company.OrgKey, &company.Name, &company.Color, &company.IconID,
			&company.IsDefault, &company.Archived, &company.Revision, &company.UsageCount); err != nil {
			return nil, err
		}
		company.IconAddress = assetAddress(company.IconID)
		companies = append(companies, company)
	}
	return companies, rows.Err()
}

// SaveCompany creates or edits a company. Names are unique after
// normalisation; the identifier is kept across renames, and a rename never
// renames an org note. Setting the default clears the previous one in the
// same transaction and affects future projects only.
func (service *Service) SaveCompany(mutation domain.Mutation, input CompanyInput) (domain.Company, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return domain.Company{}, err
	}
	return session.Once(current, mutation.IdempotencyKey, func() (domain.Company, error) {
		transaction, err := current.Catalog.Begin()
		if err != nil {
			return domain.Company{}, err
		}
		defer transaction.Rollback()
		identifier, keyChanged, err := saveCompany(transaction, mutation, input)
		if err != nil {
			return domain.Company{}, err
		}
		if err := transaction.Commit(); err != nil {
			return domain.Company{}, err
		}
		if keyChanged {
			// The org link lives in every sidecar of the company's projects.
			service.rewriteProjectsWhere(current, `company_id = ?`, identifier)
		}
		service.changed("companies")
		return companyByID(current.Catalog, identifier)
	})
}

func saveCompany(transaction *sql.Tx, mutation domain.Mutation, input CompanyInput) (string, bool, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return "", false, failures.New(failures.KindInvalidInput, "Enter a company name.")
	}
	color := strings.TrimSpace(input.Color)
	if color == "" {
		color = domain.DefaultProjectColor
	}
	if !sidecar.ValidColor(color) {
		return "", false, failures.New(failures.KindInvalidInput, "The colour must look like #087565.")
	}
	nameKey := pathkeys.NameKey(name)
	var clash string
	err := transaction.QueryRow(`SELECT id FROM companies WHERE name_key = ? AND id <> ?`, nameKey, input.ID).Scan(&clash)
	if err == nil {
		return "", false, failures.New(failures.KindNameTaken, "Another company is already called \""+name+"\".")
	}
	orgKey := sidecar.OrgKey(input.OrgKey)

	if input.ID == "" {
		if orgKey == "" {
			orgKey = sidecar.OrgKey(name)
		}
		if orgKey == "" {
			return "", false, failures.New(failures.KindInvalidInput, "The company key needs at least one letter or digit.")
		}
		if err := transaction.QueryRow(`SELECT id FROM companies WHERE org_key = ?`, orgKey).Scan(&clash); err == nil {
			return "", false, failures.New(failures.KindNameTaken, "Another company already uses the key \""+orgKey+"\".")
		}
		identifier := domain.NewIdentifier()
		if input.IsDefault {
			if _, err := transaction.Exec(`UPDATE companies SET is_default = 0 WHERE is_default = 1`); err != nil {
				return "", false, err
			}
		}
		_, err := transaction.Exec(`INSERT INTO companies (id, org_key, name, name_key, color, icon_id, is_default) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			identifier, orgKey, name, nameKey, color, nullable(input.IconID), input.IsDefault)
		return identifier, false, err
	}

	var revision int
	var previousKey string
	var archived bool
	err = transaction.QueryRow(`SELECT revision, org_key, archived_at IS NOT NULL FROM companies WHERE id = ?`, input.ID).
		Scan(&revision, &previousKey, &archived)
	if err != nil {
		return "", false, notFound(err, "This company no longer exists.")
	}
	if err := checkRevision(mutation, revision); err != nil {
		return "", false, err
	}
	if orgKey == "" {
		orgKey = previousKey
	}
	if orgKey != previousKey {
		if err := transaction.QueryRow(`SELECT id FROM companies WHERE org_key = ? AND id <> ?`, orgKey, input.ID).Scan(&clash); err == nil {
			return "", false, failures.New(failures.KindNameTaken, "Another company already uses the key \""+orgKey+"\".")
		}
	}
	if input.IsDefault && archived {
		return "", false, failures.New(failures.KindInvalidInput, "An archived company cannot be the default.")
	}
	if input.IsDefault {
		if _, err := transaction.Exec(`UPDATE companies SET is_default = 0 WHERE is_default = 1 AND id <> ?`, input.ID); err != nil {
			return "", false, err
		}
	}
	_, err = transaction.Exec(`UPDATE companies SET org_key = ?, name = ?, name_key = ?, color = ?, icon_id = ?, is_default = ?,
		revision = revision + 1 WHERE id = ?`, orgKey, name, nameKey, color, nullable(input.IconID), input.IsDefault, input.ID)
	return input.ID, orgKey != previousKey, err
}

func companyByID(executor catalogrows.Executor, identifier string) (domain.Company, error) {
	companies, err := listCompanies(executor)
	if err != nil {
		return domain.Company{}, err
	}
	for _, company := range companies {
		if company.ID == identifier {
			return company, nil
		}
	}
	return domain.Company{}, failures.New(failures.KindNotFound, "This company no longer exists.")
}

// SetDefaultCompany makes a company the default for new projects, or
// clears the default with an empty identifier. Existing projects are not
// reassigned.
func (service *Service) SetDefaultCompany(mutation domain.Mutation, companyID string) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if _, err := transaction.Exec(`UPDATE companies SET is_default = 0 WHERE is_default = 1`); err != nil {
		return err
	}
	if companyID != "" {
		result, err := transaction.Exec(`UPDATE companies SET is_default = 1, revision = revision + 1 WHERE id = ? AND archived_at IS NULL`, companyID)
		if err != nil {
			return err
		}
		if affected, _ := result.RowsAffected(); affected == 0 {
			return failures.New(failures.KindInvalidInput, "An archived or missing company cannot be the default.")
		}
	}
	if err := transaction.Commit(); err != nil {
		return err
	}
	service.changed("companies")
	return nil
}

// ArchiveCompany archives or restores a company. An archived company keeps
// its projects, leaves the pickers and stops being the default.
func (service *Service) ArchiveCompany(mutation domain.Mutation, companyID string, archived bool) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	var archivedAt any
	if archived {
		archivedAt = database.FormatTime(time.Now())
	}
	result, err := current.Catalog.Exec(`UPDATE companies SET archived_at = ?, is_default = CASE WHEN ? THEN 0 ELSE is_default END,
		revision = revision + 1 WHERE id = ?`, archivedAt, archived, companyID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return failures.New(failures.KindNotFound, "This company no longer exists.")
	}
	service.changed("companies")
	return nil
}

// DeleteCompany deletes a company. One that still has projects is refused
// unless reassignTo names where they go: another company identifier, or
// "unassigned".
func (service *Service) DeleteCompany(mutation domain.Mutation, companyID string, reassignTo string) error {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return err
	}
	var usage int
	if err := current.Catalog.QueryRow(`SELECT COUNT(*) FROM projects WHERE company_id = ?`, companyID).Scan(&usage); err != nil {
		return err
	}
	var affected []string
	if usage > 0 {
		if reassignTo == "" {
			return failures.New(failures.KindInUse, "This company still has projects. Archive it, or reassign its projects first.")
		}
		if reassignTo == companyID {
			return failures.New(failures.KindInvalidInput, "Choose another company for its projects.")
		}
		affected, err = projectIDsWhere(current.Catalog, `company_id = ?`, companyID)
		if err != nil {
			return err
		}
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if usage > 0 {
		var target any
		if reassignTo != "unassigned" {
			var exists int
			if err := transaction.QueryRow(`SELECT COUNT(*) FROM companies WHERE id = ?`, reassignTo).Scan(&exists); err != nil || exists == 0 {
				return failures.New(failures.KindNotFound, "The company to reassign to no longer exists.")
			}
			target = reassignTo
		}
		if _, err := transaction.Exec(`UPDATE projects SET company_id = ?, revision = revision + 1 WHERE company_id = ?`, target, companyID); err != nil {
			return err
		}
	}
	if _, err := transaction.Exec(`DELETE FROM companies WHERE id = ?`, companyID); err != nil {
		return err
	}
	if err := transaction.Commit(); err != nil {
		return err
	}
	for _, projectID := range affected {
		if _, err := service.rewriteProject(current, projectID); err != nil {
			service.noteFailure(current, projectID, err)
		}
	}
	service.changed("companies")
	if len(affected) > 0 {
		service.changed("projects")
	}
	return nil
}

// ensureCompany returns the company with an org key, creating a plain
// record for a key found in a sidecar or an org note that has none yet.
func ensureCompany(executor catalogrows.Executor, orgKey string, name string) (string, error) {
	if orgKey == "" {
		return "", nil
	}
	var identifier string
	if err := executor.QueryRow(`SELECT id FROM companies WHERE org_key = ?`, orgKey).Scan(&identifier); err == nil {
		return identifier, nil
	}
	if strings.TrimSpace(name) == "" {
		name = defaultCompanyName(orgKey)
	}
	nameKey := pathkeys.NameKey(name)
	var clash int
	if err := executor.QueryRow(`SELECT COUNT(*) FROM companies WHERE name_key = ?`, nameKey).Scan(&clash); err == nil && clash > 0 {
		name = name + " (" + orgKey + ")"
		nameKey = pathkeys.NameKey(name)
	}
	identifier = domain.NewIdentifier()
	_, err := executor.Exec(`INSERT INTO companies (id, org_key, name, name_key, color) VALUES (?, ?, ?, ?, ?)`,
		identifier, orgKey, name, nameKey, domain.DefaultProjectColor)
	return identifier, err
}

// shortKeyLength is the length up to which an org key reads as an acronym.
const shortKeyLength = 4

// defaultCompanyName names a company known only by its org key: "PPFA"
// for "ppfa", "Personal" for "personal".
func defaultCompanyName(orgKey string) string {
	if len(orgKey) <= shortKeyLength {
		return strings.ToUpper(orgKey)
	}
	return strings.ToUpper(orgKey[:1]) + strings.ReplaceAll(orgKey[1:], "-", " ")
}
