package access

// ActiveGrant checks the eligibility of the second participant in a
// time-limited decision. It never exposes their token or authentication hash.
// PostgreSQL independently checks the current workspace grant.
func (p *Policy) ActiveGrant(actor, role, w string) bool {
	if p == nil {
		return false
	}
	for _, a := range p.accounts {
		if id := a.identity; id.ID == actor && id.Role == role && id.Allows(w) && !id.CanCreate() {
			return true
		}
	}
	return false
}

// ServiceAdministrator checks a currently authorized Lite administrator,
// including one who manages all local workspaces. A stored expiry policy
// stops running if its owner no longer has access.
func (p *Policy) ServiceAdministrator(actor, w string) bool {
	if p == nil {
		return false
	}
	for _, a := range p.accounts {
		if id := a.identity; id.ID == actor && id.Role == "admin" && id.Allows(w) {
			return true
		}
	}
	return false
}
