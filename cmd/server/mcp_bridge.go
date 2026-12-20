package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func extractJSONRPCID(line []byte) (json.RawMessage, bool) {
	var env struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		return nil, false
	}
	trimmed := bytes.TrimSpace(env.ID)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false
	}
	return trimmed, true
}

func writeBridgeRPCError(w io.Writer, id json.RawMessage, code int, msg string) error {
	payload, err := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]interface{}{
			"code":    code,
			"message": msg,
		},
	})
	if err != nil {
		return err
	}
	_, err = w.Write(append(payload, '\n'))
	return err
}

func isJSONRPCFrame(body []byte) bool {
	var env struct {
		JSONRPC string `json:"jsonrpc"`
	}
	return json.Unmarshal(body, &env) == nil && env.JSONRPC == "2.0"
}

func extractSSEJSONRPCFrames(body []byte) [][]byte {
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var frames [][]byte
	var data bytes.Buffer
	flush := func() {
		if data.Len() == 0 {
			return
		}
		trimmed := bytes.TrimSpace(data.Bytes())
		data.Reset()
		if len(trimmed) > 0 && isJSONRPCFrame(trimmed) {
			cp := make([]byte, len(trimmed))
			copy(cp, trimmed)
			frames = append(frames, cp)
		}
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "data:") {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	flush()
	return frames
}

// runMCPBridge forwards newline-delimited JSON-RPC 2.0 messages over stdio to the running local OpenLapwing /mcp endpoint.
func runMCPBridge(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	targetURL := fs.String("url", "http://127.0.0.1:8399/mcp", "OpenLapwing Streamable HTTP MCP endpoint URL")
	apiKey := fs.String("api-key", os.Getenv("LAPWING_API_KEY"), "Optional gateway API key (or set LAPWING_API_KEY)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	endpoint := strings.TrimSpace(*targetURL)
	if endpoint == "" {
		return fmt.Errorf("--url is required")
	}

	client := &http.Client{Timeout: 5 * time.Minute}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	sessionID := ""
	protocolVersion := ""

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		reqID, hasID := extractJSONRPCID(line)

		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(line))
		if err != nil {
			fmt.Fprintf(os.Stderr, "[lapwing-mcp] invalid request: %v\n", err)
			if hasID {
				if werr := writeBridgeRPCError(os.Stdout, reqID, -32000, "invalid bridge request: "+err.Error()); werr != nil {
					return werr
				}
			}
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("User-Agent", "lapwing-mcp-bridge/1.0")
		req.Header.Set("X-Lapwing-Client", "mcp")
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}
		if protocolVersion != "" {
			req.Header.Set("MCP-Protocol-Version", protocolVersion)
		}
		if key := strings.TrimSpace(*apiKey); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}

		resp, err := client.Do(req)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[lapwing-mcp] failed to reach %s: %v\n", endpoint, err)
			if hasID {
				if werr := writeBridgeRPCError(os.Stdout, reqID, -32000, fmt.Sprintf("failed to reach %s: %v", endpoint, err)); werr != nil {
					return werr
				}
			}
			continue
		}
		if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
			sessionID = sid
		}
		if pv := strings.TrimSpace(resp.Header.Get("MCP-Protocol-Version")); pv != "" {
			protocolVersion = pv
		}
		const maxBridgeRespBytes = 16 * 1024 * 1024
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBridgeRespBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			fmt.Fprintf(os.Stderr, "[lapwing-mcp] failed to read response: %v\n", readErr)
			if hasID {
				if werr := writeBridgeRPCError(os.Stdout, reqID, -32000, "failed to read MCP response: "+readErr.Error()); werr != nil {
					return werr
				}
			}
			continue
		}
		if len(respBody) > maxBridgeRespBytes {
			msg := fmt.Sprintf("MCP response exceeds %d byte bridge limit", maxBridgeRespBytes)
			fmt.Fprintf(os.Stderr, "[lapwing-mcp] %s\n", msg)
			if hasID {
				if werr := writeBridgeRPCError(os.Stdout, reqID, -32000, msg); werr != nil {
					return werr
				}
			}
			continue
		}
		respBody = bytes.TrimSpace(respBody)
		if resp.StatusCode >= 400 && !isJSONRPCFrame(respBody) {
			msg := fmt.Sprintf("MCP endpoint returned HTTP %d: %s", resp.StatusCode, string(respBody))
			fmt.Fprintf(os.Stderr, "[lapwing-mcp] %s\n", msg)
			if hasID {
				if werr := writeBridgeRPCError(os.Stdout, reqID, -32000, msg); werr != nil {
					return werr
				}
			}
			continue
		}
		if resp.StatusCode == http.StatusAccepted || len(respBody) == 0 {
			if hasID {
				if werr := writeBridgeRPCError(os.Stdout, reqID, -32000, fmt.Sprintf("MCP endpoint returned empty body (HTTP %d) for request with id", resp.StatusCode)); werr != nil {
					return werr
				}
			}
			continue
		}
		if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
			frames := extractSSEJSONRPCFrames(respBody)
			if len(frames) == 0 {
				if hasID {
					if werr := writeBridgeRPCError(os.Stdout, reqID, -32000, "MCP SSE stream contained no JSON-RPC frame"); werr != nil {
						return werr
					}
				}
				continue
			}
			for _, frame := range frames {
				var compacted bytes.Buffer
				if err := json.Compact(&compacted, frame); err == nil {
					frame = compacted.Bytes()
				}
				if _, err := os.Stdout.Write(append(frame, '\n')); err != nil {
					return err
				}
			}
			continue
		}
		var compacted bytes.Buffer
		if err := json.Compact(&compacted, respBody); err == nil {
			respBody = compacted.Bytes()
		}
		if _, err := os.Stdout.Write(append(respBody, '\n')); err != nil {
			return err
		}
	}
	return scanner.Err()
}
