# RPM spec for NanoGate (Fedora 43/44/45 and DNF-based distributions).
#
# Offline build note (COPR/mock):
#   COPR mock environments have no network access during %%build.
#   Source0 MUST be a self-contained tarball that includes a populated
#   vendor/ directory (generated via `go mod vendor` matching go.sum).
#   The .github/workflows/copr.yaml workflow builds this tarball automatically.

%global debug_package %{nil}

Name:           nanogate
Version:        1.2.0
Release:        1%{?dist}
Summary:        One MCP endpoint for all your MCP servers, with a tiny RAM footprint
License:        MIT
URL:            https://github.com/fiandev/nanogate
Source0:        %{name}-%{version}.tar.gz

ExclusiveArch:  x86_64 aarch64

# go.mod currently requires Go 1.27.1 or newer.
BuildRequires:  golang >= 1.27

%description
NanoGate is a lightweight Model Context Protocol (MCP) Gateway written in Go.
It sits between your LLM client and any number of downstream stdio or HTTP/SSE
MCP servers, exposing them as a single unified MCP endpoint with lazy loading,
idle pruning, capability caching, automatic namespacing, and fault isolation.

%prep
%setup -q

%build
export CGO_ENABLED=0
export GOTOOLCHAIN=local
export GOCACHE="${PWD}/.gocache"

go build \
    -mod=vendor \
    -trimpath \
    -ldflags "-s -w -X main.version=%{version}" \
    -o %{name} \
    ./cmd/nanogate

%install
install -Dpm 0755 %{name} %{buildroot}%{_bindir}/%{name}

%check
./%{name} --version | grep -Fq "%{version}"
./%{name} --help >/dev/null 2>&1 || true

%files
%license LICENSE
%doc README.md
%doc configs/default.yaml.example
%{_bindir}/%{name}

%changelog
* Tue Dec 29 2026 fiandev <alfiansa@proton.me> - 1.2.0-1
- Initial RPM spec for Fedora COPR (Fedora 43/44/45 and DNF-based distros)
