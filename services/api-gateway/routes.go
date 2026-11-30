package api

// routes is the complete API surface. openapi.yaml must document every entry.
func routes() []route {
	const v = "/api/v1"
	return []route{
		{Method: "GET", Path: v + "/system", Handler: (*Server).getSystem},
		{Method: "GET", Path: v + "/openapi.yaml", Handler: (*Server).getOpenAPI},

		{Method: "POST", Path: v + "/auth/register", Handler: (*Server).register, AuthLimited: true},
		{Method: "POST", Path: v + "/auth/login", Handler: (*Server).login, AuthLimited: true},
		{Method: "POST", Path: v + "/auth/logout", MinRole: "viewer", Handler: (*Server).logout},
		{Method: "GET", Path: v + "/auth/me", MinRole: "viewer", Handler: (*Server).me},

		{Method: "GET", Path: v + "/auth/organizations", MinRole: "viewer", Handler: (*Server).listMyOrganizations},
		{Method: "POST", Path: v + "/auth/switch", MinRole: "viewer", Handler: (*Server).switchOrganization},
		{Method: "POST", Path: v + "/auth/password", MinRole: "viewer", Handler: (*Server).changePassword},
		{Method: "POST", Path: v + "/auth/password-reset", Handler: (*Server).requestPasswordReset, AuthLimited: true},
		{Method: "POST", Path: v + "/auth/password-reset/confirm", Handler: (*Server).confirmPasswordReset, AuthLimited: true},

		{Method: "GET", Path: v + "/members", MinRole: "viewer", Handler: (*Server).listMembers},
		{Method: "PATCH", Path: v + "/members/{user_id}", MinRole: "admin", Handler: (*Server).updateMember},
		{Method: "DELETE", Path: v + "/members/{user_id}", MinRole: "viewer", Handler: (*Server).removeMember},
		{Method: "POST", Path: v + "/members/{user_id}/password-reset", MinRole: "admin", Handler: (*Server).issueMemberReset},
		{Method: "GET", Path: v + "/invitations", MinRole: "admin", Handler: (*Server).listInvitations},
		{Method: "POST", Path: v + "/invitations", MinRole: "admin", Handler: (*Server).createInvitation},
		{Method: "DELETE", Path: v + "/invitations/{id}", MinRole: "admin", Handler: (*Server).revokeInvitation},
		{Method: "POST", Path: v + "/invitations/preview", Handler: (*Server).previewInvitation, AuthLimited: true},
		{Method: "POST", Path: v + "/invitations/accept", Handler: (*Server).acceptInvitation, AuthLimited: true},

		{Method: "GET", Path: v + "/tokens", MinRole: "viewer", Handler: (*Server).listTokens},
		{Method: "POST", Path: v + "/tokens", MinRole: "viewer", Handler: (*Server).createToken},
		{Method: "DELETE", Path: v + "/tokens/{id}", MinRole: "viewer", Handler: (*Server).revokeToken},

		{Method: "GET", Path: v + "/workspaces", MinRole: "viewer", Handler: (*Server).listWorkspaces},
		{Method: "POST", Path: v + "/workspaces", MinRole: "admin", Handler: (*Server).createWorkspace},

		{Method: "GET", Path: v + "/repositories", MinRole: "viewer", Handler: (*Server).listRepositories},
		{Method: "POST", Path: v + "/repositories", MinRole: "member", Handler: (*Server).createRepository},
		{Method: "GET", Path: v + "/repositories/{id}", MinRole: "viewer", Handler: (*Server).getRepository},
		{Method: "DELETE", Path: v + "/repositories/{id}", MinRole: "admin", Handler: (*Server).deleteRepository},
		{Method: "POST", Path: v + "/repositories/{id}/analyze", MinRole: "member", Handler: (*Server).analyzeRepository},
		{Method: "POST", Path: v + "/repositories/{id}/upload", MinRole: "member", Handler: (*Server).uploadRepository, Raw: true},
		{Method: "GET", Path: v + "/repositories/{id}/versions", MinRole: "viewer", Handler: (*Server).listVersions},
		{Method: "GET", Path: v + "/repositories/{id}/commits", MinRole: "viewer", Handler: (*Server).listCommits},
		{Method: "GET", Path: v + "/repositories/{id}/branches", MinRole: "viewer", Handler: (*Server).listBranches},

		{Method: "GET", Path: v + "/versions/{id}", MinRole: "viewer", Handler: (*Server).getVersion},
		{Method: "GET", Path: v + "/versions/{id}/tree", MinRole: "viewer", Handler: (*Server).getTree},
		{Method: "GET", Path: v + "/versions/{id}/files", MinRole: "viewer", Handler: (*Server).listFiles},
		{Method: "GET", Path: v + "/versions/{id}/file", MinRole: "viewer", Handler: (*Server).getFile},
		{Method: "GET", Path: v + "/versions/{id}/dependencies", MinRole: "viewer", Handler: (*Server).listDependencies},
		{Method: "GET", Path: v + "/versions/{id}/references", MinRole: "viewer", Handler: (*Server).listReferences},
		{Method: "GET", Path: v + "/versions/{id}/graph/stats", MinRole: "viewer", Handler: (*Server).graphStats},
		{Method: "GET", Path: v + "/versions/{id}/graph/search", MinRole: "viewer", Handler: (*Server).graphSearch},
		{Method: "GET", Path: v + "/versions/{id}/graph/node", MinRole: "viewer", Handler: (*Server).graphNode},
		{Method: "GET", Path: v + "/versions/{id}/graph/neighborhood", MinRole: "viewer", Handler: (*Server).graphNeighborhood},
		{Method: "GET", Path: v + "/versions/{id}/graph/files", MinRole: "viewer", Handler: (*Server).graphFiles},
		{Method: "GET", Path: v + "/versions/{id}/graph/diff", MinRole: "viewer", Handler: (*Server).graphDiff},
		{Method: "POST", Path: v + "/versions/{id}/impact", MinRole: "viewer", Handler: (*Server).analyzeImpact},
		{Method: "GET", Path: v + "/versions/{id}/quality", MinRole: "viewer", Handler: (*Server).versionQuality},
		{Method: "GET", Path: v + "/versions/{id}/findings", MinRole: "viewer", Handler: (*Server).listFindings},
		{Method: "GET", Path: v + "/quality/rules", MinRole: "viewer", Handler: (*Server).listRules},
		{Method: "PUT", Path: v + "/repositories/{id}/findings/{fingerprint}/review", MinRole: "member", Handler: (*Server).reviewFinding},
		{Method: "DELETE", Path: v + "/repositories/{id}/findings/{fingerprint}/review", MinRole: "member", Handler: (*Server).reopenFinding},
		{Method: "POST", Path: v + "/repositories/{id}/findings/{fingerprint}/fix", MinRole: "member", Handler: (*Server).fixFinding},
		{Method: "GET", Path: v + "/repositories/{id}/quality-gate", MinRole: "viewer", Handler: (*Server).getQualityGate},
		{Method: "PUT", Path: v + "/repositories/{id}/quality-gate", MinRole: "admin", Handler: (*Server).setQualityGate},

		{Method: "GET", Path: v + "/jobs", MinRole: "viewer", Handler: (*Server).listJobs},
		{Method: "GET", Path: v + "/jobs/{id}", MinRole: "viewer", Handler: (*Server).getJob},
		{Method: "POST", Path: v + "/jobs/{id}/cancel", MinRole: "member", Handler: (*Server).cancelJob},
		{Method: "GET", Path: v + "/jobs/{id}/events", MinRole: "viewer", Handler: (*Server).jobEvents, Raw: true},

		{Method: "GET", Path: v + "/ai/status", MinRole: "viewer", Handler: (*Server).getAIStatus},
		{Method: "GET", Path: v + "/ai/conversations", MinRole: "viewer", Handler: (*Server).listConversations},
		{Method: "POST", Path: v + "/ai/conversations", MinRole: "member", Handler: (*Server).createConversation},
		{Method: "GET", Path: v + "/ai/conversations/{id}", MinRole: "viewer", Handler: (*Server).getConversation},
		{Method: "DELETE", Path: v + "/ai/conversations/{id}", MinRole: "member", Handler: (*Server).deleteConversation},
		{Method: "POST", Path: v + "/ai/conversations/{id}/messages", MinRole: "member", Handler: (*Server).askFollowup},

		{Method: "GET", Path: v + "/changes", MinRole: "viewer", Handler: (*Server).listChanges},
		{Method: "POST", Path: v + "/changes", MinRole: "member", Handler: (*Server).proposeChange},
		{Method: "GET", Path: v + "/changes/{id}", MinRole: "viewer", Handler: (*Server).getChange},
		{Method: "POST", Path: v + "/changes/{id}/discard", MinRole: "member", Handler: (*Server).discardChange},
		{Method: "GET", Path: v + "/changes/{id}/patch", MinRole: "viewer", Handler: (*Server).changePatch},
		{Method: "GET", Path: v + "/changes/{id}/verification-profiles", MinRole: "viewer", Handler: (*Server).verificationProfiles},
		{Method: "POST", Path: v + "/changes/{id}/verifications", MinRole: "member", Handler: (*Server).requestVerification},
		{Method: "GET", Path: v + "/verifications/{id}", MinRole: "viewer", Handler: (*Server).getVerification},

		{Method: "GET", Path: v + "/workers", MinRole: "viewer", Handler: (*Server).listWorkers},

		{Method: "GET", Path: v + "/integrations/github", MinRole: "viewer", Handler: (*Server).githubStatus},
		{Method: "POST", Path: v + "/integrations/github/connect", MinRole: "admin", Handler: (*Server).githubConnect},
		{Method: "POST", Path: v + "/integrations/github/link", MinRole: "admin", Handler: (*Server).githubLink},
		{Method: "DELETE", Path: v + "/integrations/github/installations/{installation_id}", MinRole: "admin", Handler: (*Server).githubUnlink},
		{Method: "GET", Path: v + "/integrations/github/installations/{installation_id}/repositories", MinRole: "member", Handler: (*Server).githubRepositories},
		{Method: "POST", Path: v + "/integrations/github/webhook", Handler: (*Server).githubWebhook, Raw: true},
		{Method: "PATCH", Path: v + "/repositories/{id}/settings", MinRole: "admin", Handler: (*Server).updateRepositorySettings},
		{Method: "PUT", Path: v + "/repositories/{id}/credential", MinRole: "admin", Handler: (*Server).setCredential},
		{Method: "DELETE", Path: v + "/repositories/{id}/credential", MinRole: "admin", Handler: (*Server).deleteCredential},
		{Method: "GET", Path: v + "/audit-events", MinRole: "admin", Handler: (*Server).listAudit},
	}
}
