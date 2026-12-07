package mysql

import (
	"net"
	"strconv"
	"testing"

	mysqlv1alpha1 "github.com/tapclap/mysql-provisioning-operator/api/v1alpha1"
)

func TestDialHost(t *testing.T) {
	member := mysqlv1alpha1.MySQLMember{
		Name: "db1-1",
		Host: "db1-1.internal",
		Attributes: map[string]string{
			"publicHost": "db.example.com",
			"zone":       "a",
		},
	}

	tests := []struct {
		name         string
		attributeKey string
		member       mysqlv1alpha1.MySQLMember
		want         string
	}{
		{name: "empty key uses host", attributeKey: "", member: member, want: "db1-1.internal"},
		{name: "present attribute overrides host", attributeKey: "publicHost", member: member, want: "db.example.com"},
		{name: "missing attribute falls back to host", attributeKey: "operatorHost", member: member, want: "db1-1.internal"},
		{
			name:         "empty attribute falls back to host",
			attributeKey: "publicHost",
			member: mysqlv1alpha1.MySQLMember{
				Host:       "db1-1.internal",
				Attributes: map[string]string{"publicHost": ""},
			},
			want: "db1-1.internal",
		},
		{
			name:         "nil attributes falls back to host",
			attributeKey: "publicHost",
			member:       mysqlv1alpha1.MySQLMember{Host: "db1-1.internal"},
			want:         "db1-1.internal",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DialHost(tc.member, tc.attributeKey); got != tc.want {
				t.Fatalf("DialHost() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSQLOpenerConfigUsesConnectHostAttribute(t *testing.T) {
	member := mysqlv1alpha1.MySQLMember{
		Name: "db1-1",
		Host: "db1-1.internal",
		Port: 3307,
		Attributes: map[string]string{
			"publicHost": "db.example.com",
		},
	}
	session := Session{
		User:     "operator",
		Password: "secret",
		TLS:      &mysqlv1alpha1.ClusterTLS{Mode: mysqlv1alpha1.TLSModeSkipVerify},
	}

	cfg, err := (SQLOpener{ConnectHostAttribute: "publicHost"}).config(member, session)
	if err != nil {
		t.Fatal(err)
	}
	wantAddr := net.JoinHostPort("db.example.com", strconv.Itoa(3307))
	if cfg.Addr != wantAddr {
		t.Fatalf("addr = %q, want %q", cfg.Addr, wantAddr)
	}
	if cfg.TLS == nil || cfg.TLS.ServerName != "db.example.com" {
		t.Fatalf("tls = %#v", cfg.TLS)
	}

	fallback, err := (SQLOpener{ConnectHostAttribute: "missing"}).config(member, session)
	if err != nil {
		t.Fatal(err)
	}
	wantFallback := net.JoinHostPort("db1-1.internal", strconv.Itoa(3307))
	if fallback.Addr != wantFallback {
		t.Fatalf("fallback addr = %q, want %q", fallback.Addr, wantFallback)
	}
	if fallback.TLS == nil || fallback.TLS.ServerName != "db1-1.internal" {
		t.Fatalf("fallback tls = %#v", fallback.TLS)
	}

	explicit, err := (SQLOpener{ConnectHostAttribute: "publicHost"}).config(member, Session{
		User:     "operator",
		Password: "secret",
		TLS:      &mysqlv1alpha1.ClusterTLS{Mode: mysqlv1alpha1.TLSModeSkipVerify, ServerName: "cert.example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if explicit.TLS == nil || explicit.TLS.ServerName != "cert.example.com" {
		t.Fatalf("explicit serverName = %#v", explicit.TLS)
	}
}
