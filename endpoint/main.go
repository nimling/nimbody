package endpoint

import (
	"context"
	"errors"
	"net/http"

	"github.com/labstack/echo/v5"
	"github.com/nimling/nimbody/v2/mcp"
	"github.com/nimling/nimbody/v2/respond"
	"github.com/nimling/nimbody/v2/state"
)

const (
	APIPath    = "/api"
	StatusPath = APIPath + "/status"
	HealthPath = StatusPath + "/health"
)

type Set struct {
	Service       string
	Version       string
	Health        func(ctx context.Context) error
	MCP           *mcp.Server
	MCPAccess     []echo.MiddlewareFunc
	APIMiddleware []echo.MiddlewareFunc
	State         *state.Context
	Groups        []state.Definition
}

type Status struct {
	Service   string   `json:"service"`
	Version   string   `json:"version"`
	Endpoints []string `json:"endpoints"`
}

type Health struct {
	Healthy bool `json:"healthy"`
}

func Mount(e *echo.Echo, set Set) error {
	var operations []mcp.Operation
	if set.State != nil {
		host := *set.State
		if host.Service == "" {
			host.Service = set.Service
		}
		if host.Version == "" {
			host.Version = set.Version
		}
		operations = state.Register(host, set.APIMiddleware, set.Groups...)
		mcp.Route(e.Group(APIPath), operations...)
	}

	if set.MCP != nil {
		set.MCP.Operations = append(set.MCP.Operations, operations...)
		var names []string
		for _, operation := range set.MCP.Operations {
			names = append(names, operation.Name)
		}
		for _, page := range set.MCP.Pages {
			for _, tool := range page.Tools {
				names = append(names, tool.Name)
			}
		}
		named := map[string]bool{}
		for _, name := range names {
			if named[name] {
				return errors.New("endpoint: two tools are called " + name)
			}
			named[name] = true
		}
		set.MCP.Mount(e, set.MCPAccess...)
	}

	return nil
}

func GetStatus(set Set) echo.HandlerFunc {
	status := Status{Service: set.Service, Version: set.Version, Endpoints: []string{APIPath, StatusPath}}
	if set.State != nil {
		status.Endpoints = append(status.Endpoints, APIPath+state.Path)
	}
	if set.MCP != nil {
		status.Endpoints = append(status.Endpoints, mcp.MountPath)
	}
	return func(ctx *echo.Context) error {
		return respond.JSON(ctx, http.StatusOK, status, 1)
	}
}

func GetHealth(check func(ctx context.Context) error) echo.HandlerFunc {
	return func(ctx *echo.Context) error {
		if check != nil {
			if err := check(ctx.Request().Context()); err != nil {
				ctx.Logger().Error("health: " + err.Error())
				return respond.Error(ctx, http.StatusServiceUnavailable, "unhealthy", Health{Healthy: false})
			}
		}
		return respond.JSON(ctx, http.StatusOK, Health{Healthy: true}, 1)
	}
}
