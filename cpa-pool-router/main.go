package main

/*
#include <stdint.h>
#include <stdlib.h>

typedef struct {
	void* ptr;
	size_t len;
} cliproxy_buffer;

typedef struct {
	uint32_t abi_version;
	void* host_ctx;
	void* call;
	void* free_buffer;
} cliproxy_host_api;

typedef int (*cliproxy_plugin_call_fn)(char*, uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_plugin_free_fn)(void*, size_t);
typedef void (*cliproxy_plugin_shutdown_fn)(void);

typedef struct {
	uint32_t abi_version;
	cliproxy_plugin_call_fn call;
	cliproxy_plugin_free_fn free_buffer;
	cliproxy_plugin_shutdown_fn shutdown;
} cliproxy_plugin_api;

extern int cliproxyPluginCall(char*, uint8_t*, size_t, cliproxy_buffer*);
extern void cliproxyPluginFree(void*, size_t);
extern void cliproxyPluginShutdown(void);
*/
import "C"

import (
	"encoding/json"
	"unsafe"
)

const abiVersion uint32 = 1

var globalEngine = NewRouterEngine()

type rpcEnvelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type rpcLifecycleRequest struct {
	ConfigYAML []byte `json:"config_yaml"`
}

type rpcRegistration struct {
	SchemaVersion uint32          `json:"schema_version"`
	Metadata      rpcMetadata     `json:"metadata"`
	Capabilities  rpcCapabilities `json:"capabilities"`
}

type rpcMetadata struct {
	Name             string `json:"Name"`
	Version          string `json:"Version"`
	Author           string `json:"Author"`
	GitHubRepository string `json:"GitHubRepository"`
}

type rpcCapabilities struct {
	Scheduler                        bool `json:"scheduler"`
	SchedulerAcrossPriorities        bool `json:"scheduler_across_priorities,omitempty"`
	RequestInterceptor               bool `json:"request_interceptor"`
	RequestInterceptorOmitBodyBefore bool `json:"request_interceptor_omit_body_before,omitempty"`
	RequestInterceptorOmitBodyAfter  bool `json:"request_interceptor_omit_body_after,omitempty"`
	ManagementAPI                    bool `json:"management_api"`
}

type rpcManagementRoute struct {
	Method      string `json:"Method"`
	Path        string `json:"Path"`
	Description string `json:"Description,omitempty"`
}

type rpcManagementRegistration struct {
	Routes []rpcManagementRoute `json:"routes,omitempty"`
}

func main() {}

//export cliproxy_plugin_init
func cliproxy_plugin_init(_ *C.cliproxy_host_api, plugin *C.cliproxy_plugin_api) C.int {
	if plugin == nil {
		return 1
	}
	plugin.abi_version = C.uint32_t(abiVersion)
	plugin.call = C.cliproxy_plugin_call_fn(C.cliproxyPluginCall)
	plugin.free_buffer = C.cliproxy_plugin_free_fn(C.cliproxyPluginFree)
	plugin.shutdown = C.cliproxy_plugin_shutdown_fn(C.cliproxyPluginShutdown)
	return 0
}

//export cliproxyPluginCall
func cliproxyPluginCall(method *C.char, request *C.uint8_t, requestLen C.size_t, response *C.cliproxy_buffer) C.int {
	if response != nil {
		response.ptr = nil
		response.len = 0
	}
	if method == nil {
		writeCResponse(response, marshalError("invalid_method", "method is required"))
		return 1
	}
	var reqBytes []byte
	if request != nil && requestLen > 0 {
		reqBytes = C.GoBytes(unsafe.Pointer(request), C.int(requestLen))
	}
	out := handleRPCMethod(globalEngine, C.GoString(method), reqBytes)
	writeCResponse(response, out)
	return 0
}

//export cliproxyPluginFree
func cliproxyPluginFree(ptr unsafe.Pointer, _ C.size_t) {
	if ptr != nil {
		C.free(ptr)
	}
}

//export cliproxyPluginShutdown
func cliproxyPluginShutdown() {
	globalEngine.Stop()
}

func handleRPCMethod(engine *RouterEngine, method string, reqBytes []byte) []byte {
	switch method {
	case "plugin.register", "plugin.reconfigure":
		var req rpcLifecycleRequest
		if len(reqBytes) > 0 {
			_ = json.Unmarshal(reqBytes, &req)
		}
		cfg := parsePluginConfigYAML(req.ConfigYAML)
		engine.Configure(cfg)
		return marshalOK(rpcRegistration{
			SchemaVersion: schemaVersion,
			Metadata: rpcMetadata{
				Name:             pluginName,
				Version:          pluginVersion,
				Author:           "cpa-pool",
				GitHubRepository: "https://github.com/cpa-pool/cpa-pool-router",
			},
			Capabilities: rpcCapabilities{
				Scheduler:                        true,
				SchedulerAcrossPriorities:        true,
				RequestInterceptor:               true,
				RequestInterceptorOmitBodyBefore: true,
				RequestInterceptorOmitBodyAfter:  true,
				ManagementAPI:                    true,
			},
		})

	case "plugin.quiesce", "plugin.shutdown":
		engine.Stop()
		return marshalOK(map[string]any{})

	case "request.intercept_before":
		var req RequestInterceptRequest
		if len(reqBytes) > 0 {
			_ = json.Unmarshal(reqBytes, &req)
		}
		return marshalOK(engine.InterceptBefore(req))

	case "request.intercept_after":
		return marshalOK(RequestInterceptResponse{})

	case "scheduler.pick":
		var req SchedulerPickRequest
		if len(reqBytes) > 0 {
			_ = json.Unmarshal(reqBytes, &req)
		}
		return marshalOK(engine.Pick(req))

	case "management.register":
		return marshalOK(rpcManagementRegistration{
			Routes: []rpcManagementRoute{
				{
					Method:      "GET",
					Path:        "/plugins/cpa-pool-router/status",
					Description: "Inspect cpa-pool-router sync status and loaded rules",
				},
				{
					Method:      "POST",
					Path:        "/plugins/cpa-pool-router/sync",
					Description: "Push or pull updated routing rules from cpa-pool",
				},
			},
		})

	case "management.handle":
		var req ManagementRequest
		if len(reqBytes) > 0 {
			_ = json.Unmarshal(reqBytes, &req)
		}
		return marshalOK(engine.HandleManagement(req))

	default:
		return marshalError("unknown_method", "unsupported plugin method: "+method)
	}
}

func marshalOK(result any) []byte {
	raw, err := json.Marshal(result)
	if err != nil {
		return marshalError("marshal_error", err.Error())
	}
	out, _ := json.Marshal(rpcEnvelope{OK: true, Result: raw})
	return out
}

func marshalError(code, msg string) []byte {
	out, _ := json.Marshal(rpcEnvelope{
		OK:    false,
		Error: &rpcError{Code: code, Message: msg},
	})
	return out
}

func writeCResponse(dst *C.cliproxy_buffer, raw []byte) {
	if dst == nil || len(raw) == 0 {
		return
	}
	ptr := C.CBytes(raw)
	dst.ptr = ptr
	dst.len = C.size_t(len(raw))
}
