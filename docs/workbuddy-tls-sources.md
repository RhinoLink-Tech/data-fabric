# WorkBuddy: verified TLS data sources

The restricted WorkBuddy source wizard enables PostgreSQL and MySQL by default.
MariaDB, ClickHouse, TiDB and openGauss have independent opt-in gates.
A hosted operator can explicitly set
`DATA_FABRIC_WORKBUDDY_HOSTED_SOURCE_TYPES=true` to enable the implemented
compatible source types, subject to the available driver, address, port and
TLS policies. This setting is disabled by default and is independent of the
public-network opt-in below.

The extended candidates include GaussDB PostgreSQL, KingbaseES, Oscar,
OceanBase MySQL, TDSQL and GBase 8t, using the corresponding PostgreSQL- or
MySQL-compatible restricted connector. Protocol fixture tests do not establish
compatibility with every vendor server or version. GBase 8t remains unavailable
in the restricted read-only pool until its server-side enforcement is verified.
The running service's
`list_source_types` response is authoritative for the current instance.

Use a database account with only the privileges needed for read-only queries.
TiDB accounts must have only direct SELECT and USAGE grants: role grants and
additional privileges are rejected by this restricted connection path.

Select TLS and choose either system trust or the operator-provisioned custom
CA. The host supplied in the wizard must match the server certificate SAN.
The service resolves the name during each test or creation, checks the selected
IPv4 address and port against its network policy, then stores that fixed IP
with the original certificate name. It does not follow subsequent DNS changes;
reconnect the source when its approved address changes.

Operators may opt into public IPv4 database endpoints with
`DATA_FABRIC_WORKBUDDY_PUBLIC_DATABASES=true`. This is disabled by default.
Public endpoints require verified TLS and a port in
`DATA_FABRIC_WORKBUDDY_ALLOWED_PORTS`; private, loopback, link-local and other
reserved addresses are not accepted by this public-address rule. Explicit
operator CIDR allowlists still apply to private endpoints. Keep outbound network
controls and rate limits appropriate to the deployment: opting in permits
authenticated users to attempt connections to public endpoints on permitted
ports. A cloud database's firewall must also allow the Data Fabric server's
outbound address.

The suggested ports are PostgreSQL 5432, MySQL/MariaDB 3306, TiDB 4000, and
ClickHouse native 9440 with TLS. Suggestions do not open a
port; operators must explicitly allow the chosen port. Public endpoints always
require TLS, including on a normally plaintext default port.
The wizard also suggests the registered drivers' default ports for the
compatible domestic databases; verify those defaults and TLS support against
the actual server before use.

To configure one custom CA, mount an administrator-controlled PEM bundle as a
regular file in the service container and set
DATA_FABRIC_WORKBUDDY_CA_FILE to its container path. Restart all service
instances with the same CA and network policy after configuration changes. The
browser accepts only the trust alias custom or system, never a filesystem
path, private key, weak TLS mode, or arbitrary server-name override. The custom
trust roots are loaded into memory at startup. Custom CA loading currently requires
a Unix platform with secure no-follow, non-blocking file opening; other
platforms fail closed and can use system trust.

The wizard currently handles IPv4 destinations and does not support
client-certificate authentication. Non-TLS connections are available only for
explicitly allowlisted destinations. Other database products remain subject to
their driver and network-policy support; registration alone does not enable
their use in this wizard. See the source support catalog for version-specific
evidence.

Run scripts/test-workbuddy-tls.sh with Docker, OpenSSL, and Go installed to
exercise isolated synthetic TLS-enabled PostgreSQL and MySQL containers. The
script only creates its uniquely named test containers and temporary synthetic
certificates.

For the public-endpoint policy and onboarding flow, run
`python3 scripts/test-workbuddy-public-tls.py`. It uses the locally cached
`postgres:17-alpine` and `alpine:3.22` images without pulling, creates a
temporary internal Docker network in `11.222.198.0/24`, and removes its test
container and network afterward. Ensure that subnet does not overlap a network
you need while the test is running. Set `GO_BINARY` if Go is not on your PATH.
