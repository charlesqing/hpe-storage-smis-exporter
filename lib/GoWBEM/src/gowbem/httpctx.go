//    Copyright (C) 2016  Chen Yan
//
//    This program is free software: you can redistribute it and/or modify
//    it under the terms of the GNU General Public License as published by
//    the Free Software Foundation, either version 3 of the License, or
//    (at your option) any later version.

package gowbem

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
)

// MaxResponseBytes caps a single CIM response. Array providers should return
// far less than this; the limit prevents a broken or hostile endpoint from
// exhausting memory (TLS verification may be disabled on these connections).
const MaxResponseBytes = 64 << 20 // 64 MiB

// newRequest builds a request bound to the connection's context when present.
func (conn *WBEMConnection) newRequest(method, url string, content []byte) (*http.Request, error) {
	if conn.ctx != nil {
		return http.NewRequestWithContext(conn.ctx, method, url, bytes.NewReader(content))
	}
	return http.NewRequest(method, url, bytes.NewReader(content))
}

// readResponse reads at most MaxResponseBytes+1 bytes and fails if the body is
// larger, instead of buffering an unbounded amount of data.
func readResponse(body io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, MaxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxResponseBytes {
		return nil, fmt.Errorf("CIM response exceeds %d bytes", MaxResponseBytes)
	}
	return data, nil
}
