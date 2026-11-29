// Package northbound serves the LLM-facing side over stdio or HTTP/SSE.
package northbound

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/fiandev/nanogate/internal/mcp"
)

// Handler processes a single incoming JSON-RPC request.
// emit may be called zero or more times to stream intermediate JSON-RPC
// notifications/chunks before returning the final Response.
type Handler interface {
	Handle(ctx context.Context, req mcp.Request, emit func(json.RawMessage) error) (mcp.Response, error)
}

func buildResponse(req mcp.Request, resp mcp.Response, err error) mcp.Response {
	if err != nil {
		var rpcErr *mcp.RPCError
		if !errors.As(err, &rpcErr) {
			rpcErr = mcp.NewInternalError(err.Error())
		}
		return *mcp.NewErrorResponse(req.ID, rpcErr)
	}
	if resp.JSONRPC == "" {
		resp.JSONRPC = mcp.JSONRPCVersion
	}
	if len(resp.ID) == 0 && len(req.ID) > 0 {
		resp.ID = req.ID
	}
	return resp
}
