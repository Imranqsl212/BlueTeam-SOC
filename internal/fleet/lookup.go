package fleet

import "database/sql"

// ActiveAlias uses the unique active alias index, including for devices
// enrolled off the current UI page. A prior, revoked owner never qualifies.
func (m *Manager) ActiveAlias(workspace, alias string) ([]Device, error) {
	if !workspacePattern.MatchString(workspace) || !aliasPattern.MatchString(alias) {
		return nil, ErrInvalid
	}
	result := []Device{}
	if m.indexID != "" {
		err := m.withIndex(false, func(db *sql.DB) error {
			row := db.QueryRow(selectDevice+" WHERE workspace=? AND alias=? AND revoked=0", workspace, alias)
			d, _, err := readDevice(row)
			if err == sql.ErrNoRows {
				return nil
			}
			if err != nil {
				return ErrUnavailable
			}
			result = append(result, d.Device)
			return nil
		})
		return result, err
	}
	err := m.access(false, func(r *registry) error {
		for _, d := range r.Devices {
			if !d.Revoked && d.Workspace == workspace && d.Alias == alias {
				result = append(result, d.Device)
			}
		}
		return nil
	})
	return result, err
}

// EnrollmentStatus atomically reports the active device for an alias and
// whether one exact, unspent grant is still live. The browser supplies only
// the SHA-256 token digest already used as the registry key, never the token.
func (m *Manager) EnrollmentStatus(workspace, alias, tokenHash string) ([]Device, bool, error) {
	if !workspacePattern.MatchString(workspace) || !aliasPattern.MatchString(alias) || !digestPattern.MatchString(tokenHash) {
		return nil, false, ErrInvalid
	}
	devices := []Device{}
	pending := false
	if m.indexID != "" {
		err := m.gate(false, func() error {
			// Grant creation and redemption both hold this lock. Reading both
			// records under the shared lock prevents a replacement from
			// appearing between the grant check and alias lookup.
			return m.fileLock("enrollment.lock", false, func() error {
				return m.useIndex(func(db *sql.DB) error {
					_, grant, err := readGrant(db.QueryRow(selectGrant+" WHERE token_hash=? AND workspace=? AND alias=?", tokenHash, workspace, alias))
					if err != nil && err != sql.ErrNoRows {
						return ErrUnavailable
					}
					grantFound := err == nil
					device, _, err := readDevice(db.QueryRow(selectDevice+" WHERE workspace=? AND alias=? AND revoked=0", workspace, alias))
					if err == nil {
						devices = append(devices, device.Device)
					} else if err != sql.ErrNoRows {
						return ErrUnavailable
					}
					if grantFound {
						pending = grant.ExpiresAt.After(m.now())
					}
					return nil
				})
			})
		})
		return devices, pending, err
	}
	err := m.access(false, func(r *registry) error {
		for _, d := range r.Devices {
			if !d.Revoked && d.Workspace == workspace && d.Alias == alias {
				devices = append(devices, d.Device)
			}
		}
		if grant, ok := r.Grants[tokenHash]; ok {
			pending = grant.Workspace == workspace && grant.Alias == alias && grant.ExpiresAt.After(m.now())
		}
		return nil
	})
	return devices, pending, err
}
