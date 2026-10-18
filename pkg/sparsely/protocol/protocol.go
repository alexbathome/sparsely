// Package protocol defines the wire format between `sparsely build` and
// `sparsely serve`.
//
// The client sends one byte with the open output file attached as SCM_RIGHTS
// ancillary data, then a JSON Request. The server answers with a stream of
// JSON Events, ending with one that has Done set.
package protocol

import "github.com/alexbathome/sparsely/pkg/sparsely/spec"

const DefaultSocket = "/run/sparsely/sparsely.sock"

type Request struct {
	Spec spec.Spec `json:"spec"`
}

type Event struct {
	Log   string `json:"log,omitempty"`
	Done  bool   `json:"done,omitempty"`
	Error string `json:"error,omitempty"`
}
