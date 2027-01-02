# Fedora COPR Packaging & CI

This guide documents how NanoGate RPM packages are built and published to [Fedora COPR](https://copr.fedorainfracloud.org/) for Fedora 43, Fedora 44, Fedora 45, and other DNF-based distributions.

Files involved:
- RPM spec: [`packaging/nanogate.spec`](../packaging/nanogate.spec)
- CI workflow: [`.github/workflows/copr.yaml`](../.github/workflows/copr.yaml)

## Prerequisites & Compatibility Notes

- `go.mod` currently requires **Go `1.27.1` or newer**.
- The RPM build runs with `GOTOOLCHAIN=local`, `CGO_ENABLED=0`, and `-mod=vendor` because COPR `mock` build roots do **not** have internet access during `%build`.
- Chroots for older enterprise distributions (`epel-9-*`, `epel-10-*`, `centos-stream-9-*`, `centos-stream-10-*`) may fail to build unless a Go `>= 1.27` toolchain package is available in that chroot. Enable them in COPR only after confirming the available Go version in the build root.

## 1. Create a Fedora COPR Project

1. Sign in to [copr.fedorainfracloud.org](https://copr.fedorainfracloud.org/).
2. Click **New Project** and set a project name (for example `nanogate`).
3. Under **Chroots**, enable the target repositories you want to publish:
   - `fedora-43-x86_64`, `fedora-43-aarch64`
   - `fedora-44-x86_64`, `fedora-44-aarch64`
   - `fedora-45-x86_64`, `fedora-45-aarch64`
   - Optional DNF-based targets (subject to Go `>= 1.27` availability and COPR support):
     - `epel-9-x86_64`, `epel-9-aarch64`
     - `epel-10-x86_64`, `epel-10-aarch64`
     - `centos-stream-9-x86_64`, `centos-stream-10-x86_64`

You can verify the exact chroot names currently supported by your COPR instance with:

```sh
copr-cli list-chroots
```

4. Open **API** (`https://copr.fedorainfracloud.org/api/`) to retrieve your `login`, `username`, and `token`.

## 2. Configure GitHub Secrets & Variables

In your GitHub repository: **Settings → Secrets and variables → Actions**.

### Secrets
| Name | Required | Description |
| --- | --- | --- |
| `COPR_LOGIN` | Yes | `login` value from the COPR API page |
| `COPR_USERNAME` | Yes | Your COPR username |
| `COPR_TOKEN` | Yes | `token` value from the COPR API page |
| `COPR_HUB` | No | Custom COPR hub URL (defaults to `https://copr.fedorainfracloud.org`) |

### Variables (or Secrets)
| Name | Required | Description |
| --- | --- | --- |
| `COPR_PROJECT` | Yes | COPR project name (e.g. `nanogate`) |

Never commit tokens or `~/.config/copr` to the repository.

## 3. Running the CI Workflow

- **Automatic release**: Push a version tag on `master` (e.g. `git tag v1.2.0 master && git push origin v1.2.0`). The workflow builds a vendored source tarball, generates the SRPM, uploads it as a workflow artifact, and submits the build to COPR.
- **Manual run (`workflow_dispatch`)**: Trigger **COPR** from the Actions tab. `dry_run` defaults to `true`, so you can verify SRPM generation and download the artifact without submitting to COPR. Optionally override `version` or `chroots`.

## 4. Installing via DNF

Once a COPR build succeeds, users can install NanoGate with:

```sh
sudo dnf copr enable <copr-username>/<copr-project>
sudo dnf install nanogate
```

Verify the installation:

```sh
nanogate --version
```

## 5. Building the SRPM Locally

To test SRPM generation locally (without deploying):

```sh
VERSION=1.2.0
RPMTOP=$(mktemp -d)
STAGE=$(mktemp -d)/nanogate-${VERSION}
mkdir -p "${RPMTOP}"/{BUILD,BUILDROOT,RPMS,SOURCES,SPECS,SRPMS} "${STAGE}"

go mod vendor
tar -cf - --exclude='./.git' --exclude='./bin' --exclude='./dist' \
  --exclude='./docs/node_modules' --exclude='./.env*' . | tar -xf - -C "${STAGE}"
tar -czf "${RPMTOP}/SOURCES/nanogate-${VERSION}.tar.gz" -C "$(dirname "${STAGE}")" "nanogate-${VERSION}"

cp packaging/nanogate.spec "${RPMTOP}/SPECS/nanogate.spec"
rpmbuild -bs --define "_topdir ${RPMTOP}" --define "dist %{nil}" "${RPMTOP}/SPECS/nanogate.spec"
```
