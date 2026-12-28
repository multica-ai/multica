package main

import (
	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/handler"
)

// registerPluginExtensionRoutes adds the structured data and minimal
// cross-resource Action API routes without changing the existing route table.
func registerPluginExtensionRoutes(r chi.Router, h *handler.Handler) {
	r.Get("/data/{entity}", h.ListPluginData)
	r.Post("/data/{entity}", h.CreatePluginData)
	r.Get("/data/{entity}/{record_id}", h.GetPluginData)
	r.Patch("/data/{entity}/{record_id}", h.PatchPluginData)
	r.Delete("/data/{entity}/{record_id}", h.DeletePluginData)
	r.Get("/tasks", h.ListPluginTasks)
	r.Post("/tasks", h.CreatePluginTask)
	r.Get("/agents", h.ListPluginAgents)
	r.Get("/members", h.ListPluginMembers)
}
