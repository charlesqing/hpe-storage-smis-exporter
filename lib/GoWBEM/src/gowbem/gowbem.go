//    Copyright (C) 2016  Chen Yan
//
//    This program is free software: you can redistribute it and/or modify
//    it under the terms of the GNU General Public License as published by
//    the Free Software Foundation, either version 3 of the License, or
//    (at your option) any later version.
//
//    This program is distributed in the hope that it will be useful,
//    but WITHOUT ANY WARRANTY; without even the implied warranty of
//    MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
//    GNU General Public License for more details.
//
//    You should have received a copy of the GNU General Public License
//    along with this program.  If not, see <http://www.gnu.org/licenses/>.
//
//    Author: Chen Yan <leochenlinux@gmail.com>

package gowbem

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	SchemeHttp       string        = "http"
	SchemeHttps      string        = "https"
	DefaultPortHttp  int           = 5988
	DefaultPortHttps int           = 5989
	DefaultNamespace string        = "root/cimv2"
	DefaultTimeout   time.Duration = 120 * time.Second
)

type WBEMConnection struct {
	scheme    string
	host      string
	port      int
	username  string
	password  string
	namespace string
	httpc     *http.Client
	ctx       context.Context // optional per-request context; set by owner before a call
}

// SetContext binds subsequent CIM requests on this connection to ctx, so a
// cancelled scrape aborts in-flight HTTP immediately. ClearContext removes it.
// Callers must serialize access to a connection (one owner at a time).
func (conn *WBEMConnection) SetContext(ctx context.Context) { conn.ctx = ctx }
func (conn *WBEMConnection) ClearContext()                  { conn.ctx = nil }

func defaultPortMap(scheme string) int {
	switch scheme {
	case "http":
		return DefaultPortHttp
	case "https":
		return DefaultPortHttps
	}
	return DefaultPortHttp
}

func NewWBEMConn(urlstr string) (*WBEMConnection, error) {
	res, err := url.Parse(urlstr)
	if nil != err {
		return nil, err
	}

	var conn WBEMConnection
	host := strings.Split(res.Host, ":")
	for i, sub := range host {
		if 0 == i {
			conn.host = sub
		} else if 1 == i {
			conn.port, _ = strconv.Atoi(sub)
		}
	}
	conn.scheme = strings.ToLower(res.Scheme)
	if nil != res.User {
		conn.username = res.User.Username()
		conn.password, _ = res.User.Password()
	}
	if 0 != len(res.Path) {
		conn.namespace = string([]byte(res.Path)[1:])
	}
	if SchemeHttp != conn.scheme && SchemeHttps != conn.scheme {
		conn.scheme = SchemeHttp
	}
	if 0 == conn.port {
		conn.port = defaultPortMap(conn.scheme)
	}
	if "" == conn.namespace {
		conn.namespace = DefaultNamespace
	}
	conn.httpc = &http.Client{
		Timeout: DefaultTimeout,
	}
	if SchemeHttps == conn.scheme {
		conn.httpc.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		}
	}
	return &conn, nil
}

func (conn *WBEMConnection) GetScheme() string {
	return conn.scheme
}

func (conn *WBEMConnection) GetHostAddr() string {
	return conn.host
}

func (conn *WBEMConnection) GetHostPort() int {
	return conn.port
}

func (conn *WBEMConnection) GetUserName() string {
	return conn.username
}

func (conn *WBEMConnection) GetPassword() string {
	return conn.password
}

func (conn *WBEMConnection) GetNamespace() string {
	return conn.namespace
}

func (conn *WBEMConnection) SetNamespace(namespace string) {
	conn.namespace = namespace
	if "" == conn.namespace {
		conn.namespace = DefaultNamespace
	}
}

func (conn *WBEMConnection) GetHttpTimeout() time.Duration {
	return conn.httpc.Timeout
}

func (conn *WBEMConnection) SetHttpTimeout(timeout time.Duration) {
	conn.httpc.Timeout = timeout
}

// SetTLSInsecureSkipVerify controls whether the HTTPS client verifies
// the server's TLS certificate. Set to true to skip verification (insecure).
func (conn *WBEMConnection) SetTLSInsecureSkipVerify(skip bool) {
	if conn.httpc.Transport == nil {
		conn.httpc.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: skip},
		}
		return
	}
	t, ok := conn.httpc.Transport.(*http.Transport)
	if !ok {
		return
	}
	if t.TLSClientConfig == nil {
		t.TLSClientConfig = &tls.Config{InsecureSkipVerify: skip}
		return
	}
	t.TLSClientConfig.InsecureSkipVerify = skip
}
