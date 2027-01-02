package web

import (
	"io"
	"io/fs"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/sqlwarden/assets"
)

// routes mounts every handler. Routes carry no permission gates: each
// service authorizes its own methods, and the path middleware only enters the
// organization and parses the resource ids.
func (app *application) routes() http.Handler {
	mux := chi.NewRouter()

	mux.NotFound(app.notFound)
	mux.MethodNotAllowed(app.methodNotAllowed)

	mux.Use(app.requestLoggingContext)
	mux.Use(app.logAccess)
	mux.Use(app.recoverPanic)
	mux.Use(middleware.Compress(5))

	mux.With(app.noStoreCache).Post("/api/setup", app.setup)
	mux.With(app.noStoreCache).Get("/api/setup/status", app.setupStatus)

	mux.Route("/api/v1", app.apiRoutes)
	if app.mcpHandler != nil {
		mux.With(app.noStoreCache).Handle("/mcp", app.mcpHandler)
	}

	staticFS, err := fs.Sub(assets.EmbeddedFiles, "static")
	if err != nil {
		panic(err)
	}
	mux.Get("/*", app.spaHandler(staticFS))

	return mux
}

func (app *application) apiRoutes(r chi.Router) {
	// API responses must never be HTTP-cached by the browser; see noStoreCache.
	r.Use(app.noStoreCache)
	r.Use(app.authenticateV1)

	r.Post("/auth/register", app.registerAccount)
	r.Post("/auth/login", app.loginAccount)
	r.Post("/auth/refresh", app.refreshToken)
	r.Post("/auth/logout", app.logoutAccount)
	r.With(app.requireAccount).Get("/instance/capabilities", app.getEditionCapabilities)
	if app.editionHandler != nil {
		r.With(app.requireAccount).Mount("/ee", app.editionHandler)
	}
	r.Get("/invitations/{token}", app.getOrganizationInvitation)
	r.Post("/invitations/{token}/accept", app.acceptOrganizationInvitation)

	r.With(app.requireAccount).Post("/orgs", app.createOrg)

	r.Route("/instance", app.instanceRoutes)

	r.Group(app.accountRoutes)

	r.Route("/orgs/{org_slug}", app.orgRoutes)
}

func (app *application) instanceRoutes(r chi.Router) {
	r.Use(app.requireAccount)
	r.Get("/admins", app.listInstanceAdmins)
	r.Get("/accounts", app.listInstanceAccounts)
	r.Get("/orgs", app.listOrganizations)
	r.Get("/settings", app.getInstanceSettings)
	r.Patch("/settings", app.updateInstanceSettings)
	r.Get("/configuration", app.getInstanceConfiguration)
	r.Post("/admins", app.addInstanceAdmin)
	r.Post("/accounts", app.createInstanceAccount)
	r.Get("/accounts/{account_id}/sessions", app.listInstanceAccountSessions)
	r.Delete("/accounts/{account_id}/sessions", app.revokeInstanceAccountSessions)
	r.Delete("/accounts/{account_id}/sessions/{session_id}", app.revokeInstanceAccountSession)
	r.Delete("/admins/{account_id}", app.removeInstanceAdmin)
	r.Post("/encryption/rotate", app.rotateEncryptionKeysHandler)
}

func (app *application) accountRoutes(r chi.Router) {
	r.Use(app.requireAccount)
	r.Get("/account", app.getAccount)
	r.Patch("/account", app.updateAccount)
	r.Patch("/account/password", app.updateAccountPassword)
	r.Get("/account/orgs", app.getAccountOrgs)
	r.Get("/account/tokens", app.listPersonalAccessTokens)
	r.Post("/account/tokens", app.createPersonalAccessToken)
	r.Delete("/account/tokens/{token_id}", app.revokePersonalAccessToken)
	r.Get("/account/sessions", app.listAccountSessions)
	r.Delete("/account/sessions", app.revokeAccountSessions)
	r.Delete("/account/sessions/{session_id}", app.revokeAccountSession)
	r.Get("/session", app.getSession)

	r.Get("/engines", app.listEngines)
	r.Get("/engines/{engine_id}", app.getEngine)
	r.Get("/engines/{engine_id}/completion-vocabulary", app.getEngineCompletionVocabulary)
	r.Get("/engines/{driver}/connection-fields", app.getEngineConnectionFields)
}

func (app *application) orgRoutes(r chi.Router) {
	r.Use(app.requireAccount, app.orgScope)

	r.Get("/", app.getOrg)
	r.Patch("/", app.updateOrg)
	r.Delete("/", app.deleteOrg)
	r.Get("/mcp-settings", app.getMCPSettings)
	r.Patch("/mcp-settings", app.updateMCPSettings)
	r.Get("/tokens", app.listOrganizationTokens)
	r.Delete("/tokens/{token_id}", app.revokeOrganizationToken)
	r.Get("/runtime-settings", app.getOrganizationRuntimeSettings)
	r.Patch("/runtime-settings", app.updateOrganizationRuntimeSettings)
	r.Delete("/query-history", app.purgeOrganizationQueryHistory)
	r.Delete("/query-favorites", app.purgeOrganizationQueryFavorites)

	r.Route("/members", func(r chi.Router) {
		r.Get("/", app.listOrgMembers)
		r.Get("/{account_id}", app.getOrgMember)
		r.Get("/{account_id}/teams", app.listOrgMemberTeams)
		r.Get("/{account_id}/sessions", app.listOrgMemberAccessSessions)
		r.Delete("/{account_id}/sessions/{session_id}", app.revokeOrgMemberAccessSession)
		r.Patch("/{account_id}", app.updateOrgMemberRole)
		r.Delete("/{account_id}", app.removeOrgMember)
	})

	r.Route("/invitations", func(r chi.Router) {
		r.Get("/", app.listOrganizationInvitations)
		r.Post("/", app.createOrganizationInvitation)
		r.Post("/{invitation_id}/resend", app.resendOrganizationInvitation)
		r.Delete("/{invitation_id}", app.revokeOrganizationInvitation)
	})

	r.Route("/teams", func(r chi.Router) {
		r.Get("/", app.listTeams)
		r.Post("/", app.createTeam)
		r.Route("/{team_slug}", func(r chi.Router) {
			r.Get("/", app.getTeam)
			r.Patch("/", app.updateTeam)
			r.Delete("/", app.deleteTeam)
			r.Get("/members", app.listTeamMembers)
			r.Post("/members", app.addTeamMember)
			r.Delete("/members/{account_id}", app.removeTeamMember)
		})
	})

	r.Route("/roles", func(r chi.Router) {
		r.Get("/", app.listRoles)
		r.Post("/", app.createRole)
		r.Get("/{role_id}", app.getRole)
		r.Patch("/{role_id}", app.updateRole)
		r.Delete("/{role_id}", app.deleteRole)
	})

	r.Route("/policies", func(r chi.Router) {
		r.Get("/", app.listOrgPolicies)
		r.Post("/", app.grantOrgPolicy)
		r.Get("/{binding_id}", app.getOrgPolicy)
		r.Delete("/{binding_id}", app.revokeOrgPolicy)
	})

	r.Get("/permissions", app.listPermissions)
	r.Get("/permissions/effective", app.getEffectivePermissions)

	r.Route("/workspaces", func(r chi.Router) {
		r.Get("/", app.listWorkspaces)
		r.Post("/", app.createWorkspace)
		r.Route("/{ws_id}", app.workspaceRoutes)
	})
}

func (app *application) workspaceRoutes(r chi.Router) {
	r.Use(app.workspacePath)
	r.Get("/", app.getWorkspace)
	r.Patch("/", app.updateWorkspace)
	r.Delete("/", app.deleteWorkspace)
	r.Get("/sessions", app.listActiveSessions)
	r.Delete("/sessions/{session_id}", app.revokeWorkspaceDatabaseSession)
	r.Route("/jobs", func(r chi.Router) {
		r.Get("/", app.listWorkspaceJobs)
		r.Get("/{job_id}", app.getWorkspaceJob)
		r.Get("/{job_id}/events", app.listWorkspaceJobEvents)
		r.Post("/{job_id}/cancel", app.cancelWorkspaceJob)
	})

	r.Get("/permissions", app.listWorkspacePermissions)

	r.Route("/files/private", app.privateFileRoutes)

	r.Route("/files/shared", app.sharedFileRoutes)

	r.Route("/users", func(r chi.Router) {
		r.Get("/", app.listWorkspaceMembers)
		r.Get("/effective", app.listWorkspaceEffectiveMembers)
		r.Post("/", app.addWorkspaceMember)
		r.Delete("/{account_id}", app.removeWorkspaceMember)
	})

	r.Route("/teams", func(r chi.Router) {
		r.Get("/", app.listWorkspaceTeams)
		r.Post("/", app.addWorkspaceTeam)
		r.Delete("/{team_id}", app.removeWorkspaceTeam)
	})

	r.Route("/roles", func(r chi.Router) {
		r.Get("/", app.listWorkspaceRoles)
		r.Post("/", app.createWorkspaceRole)
		r.Get("/{role_id}", app.getWorkspaceRole)
		r.Patch("/{role_id}", app.updateWorkspaceRole)
		r.Delete("/{role_id}", app.deleteWorkspaceRole)
	})

	r.Route("/policies", func(r chi.Router) {
		r.Get("/", app.listWorkspacePolicies)
		r.Post("/", app.grantWorkspacePolicy)
		r.Get("/{binding_id}", app.getWorkspacePolicy)
		r.Delete("/{binding_id}", app.revokeWorkspacePolicy)
	})

	r.Route("/environments", app.environmentRoutes)

	r.Route("/query-favorites", func(r chi.Router) {
		r.Get("/", app.listQueryFavorites)
		r.Post("/", app.createQueryFavorite)
		r.Patch("/{favorite_id}", app.updateQueryFavorite)
		r.Delete("/{favorite_id}", app.deleteQueryFavorite)
	})

	r.Get("/history", app.listWorkspaceQueryHistory)

	r.Route("/connections", func(r chi.Router) {
		r.Post("/test", app.testConnection)
		r.Get("/", app.listConnections)
		r.Post("/", app.createConnection)
		r.Route("/{conn_id}", func(r chi.Router) {
			r.Use(revealNoStore, app.connectionPath)
			app.connectionRoutes(r)
		})
	})
}

func (app *application) environmentRoutes(r chi.Router) {
	r.Get("/", app.listEnvironments)
	r.Post("/", app.createEnvironment)
	r.Route("/{env_id}", func(r chi.Router) {
		r.Use(app.environmentPath)
		r.Get("/", app.getEnvironment)
		r.Patch("/", app.updateEnvironment)
		r.Delete("/", app.deleteEnvironment)

		// Create and test authorize conn:create on the environment
		// here, and on the workspace under /connections below.
		r.Route("/connections", func(r chi.Router) {
			r.Post("/test", app.testConnection)
			r.Get("/", app.listConnections)
			r.Post("/", app.createConnection)
		})
	})
}

func (app *application) sharedFileRoutes(r chi.Router) {
	r.Get("/", app.listSharedWorkspaceFiles)
	r.Post("/", app.createSharedWorkspaceFile)
	r.Get("/browser", app.browseSharedWorkspaceFiles)
	r.Get("/recent", app.listRecentSharedWorkspaceFiles)
	r.Get("/search", app.searchSharedWorkspaceFiles)
	r.Route("/{file_id}", func(r chi.Router) {
		r.Get("/", app.getSharedWorkspaceFile)
		r.Patch("/", app.updateSharedWorkspaceFile)
		r.Delete("/", app.deleteSharedWorkspaceFile)
		r.Get("/content", app.getSharedWorkspaceFileContent)
		r.Put("/content", app.updateSharedWorkspaceFileContent)
	})
}

func (app *application) privateFileRoutes(r chi.Router) {
	r.Get("/", app.listPrivateWorkspaceFiles)
	r.Post("/", app.createPrivateWorkspaceFile)
	r.Get("/browser", app.browsePrivateWorkspaceFiles)
	r.Get("/recent", app.listRecentPrivateWorkspaceFiles)
	r.Get("/search", app.searchPrivateWorkspaceFiles)
	r.Route("/{file_id}", func(r chi.Router) {
		r.Get("/", app.getPrivateWorkspaceFile)
		r.Patch("/", app.updatePrivateWorkspaceFile)
		r.Post("/duplicate", app.duplicatePrivateWorkspaceFile)
		r.Delete("/", app.deletePrivateWorkspaceFile)
		r.Get("/content", app.getPrivateWorkspaceFileContent)
		r.Put("/content", app.updatePrivateWorkspaceFileContent)
	})
}

func (app *application) spaHandler(staticFS fs.FS) http.HandlerFunc {
	fileServer := http.FileServer(http.FS(staticFS))

	return func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path[1:]
		if path == "" {
			path = "index.html"
		}

		_, err := staticFS.Open(path)
		if err != nil {
			indexFile, err := staticFS.Open("index.html")
			if err != nil {
				http.Error(w, "index.html not found", http.StatusNotFound)
				return
			}
			defer func() { _ = indexFile.Close() }()

			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.Copy(w, indexFile)
			return
		}

		fileServer.ServeHTTP(w, r)
	}
}

// connectionRoutes mounts the routes under one connection.
func (app *application) connectionRoutes(r chi.Router) {
	r.Get("/", app.getConnection)
	r.Patch("/", app.updateConnection)
	r.Delete("/", app.deleteConnection)
	r.Post("/secrets/{name}/reveal", app.revealConnectionSecret)
	r.Post("/connect", app.connectToDatabase)
	r.Delete("/session", app.disconnectFromDatabase)
	r.Post("/session/cancel", app.cancelDatabaseStatement)
	r.Post("/query-cursors", app.startQueryCursor)
	r.Post("/query-cursors/{query_cursor_id}/fetch", app.fetchQueryCursor)
	r.Delete("/query-cursors/{query_cursor_id}", app.closeQueryCursor)
	r.Post("/query", app.executeQuery)
	r.Route("/transaction", func(r chi.Router) {
		r.Get("/", app.getTransactionStatus)
		r.Post("/mode", app.setTransactionMode)
		r.Post("/commit", app.commitTransaction)
		r.Post("/rollback", app.rollbackTransaction)
	})
	r.Route("/history", func(r chi.Router) {
		r.Get("/", app.listQueryHistory)
		r.Post("/", app.createQueryHistoryEntry)
		r.Delete("/", app.clearQueryHistoryForConnection)
		r.Delete("/{history_id}", app.deleteQueryHistoryEntry)
	})
	r.Post("/completion", app.completeConnectionSQL)
	r.Post("/exports", app.createConnectionExport)
	r.Post("/exports/download", app.downloadConnectionExport)
	r.Get("/schema/completion-index", app.getConnectionCompletionIndex)
	r.Post("/schema/objects", app.getConnectionSchemaObjects)
	r.Get("/schema/object/definition", app.getConnectionSchemaObjectDefinition)
	r.Get("/schema/relationships", app.getConnectionSchemaRelationships)
	r.Get("/schema/tree", app.getConnectionSchemaTree)
	r.Get("/schema/nodes", app.getConnectionSchemaNodes)
	r.Post("/schema/refresh", app.refreshConnectionSchemaNodes)
	r.Post("/schema/mutations", app.applyConnectionDDL)
	r.Post("/schema/statements", app.generateConnectionStatement)
}
