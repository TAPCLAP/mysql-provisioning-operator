# Using the operator

[Русская версия](usage.ru.md)

API group: `mysql-provisioning.tapclap.com/v1alpha1`.

The operator reconciles four resources. Platform objects live in the operator namespace (the Helm release namespace, usually `mysql-provisioning-system`). Tenant objects live next to the application.

| Resource | Who writes it | What it does |
|---|---|---|
| `MySQLCluster` | platform | Addresses, admin Secret, TLS, and how the master is chosen |
| `MySQLTenant` | platform | Which namespaces may create which names, hosts, targets, and privileges |
| `MySQLDatabase` | tenant | `CREATE DATABASE` on the selected members |
| `MySQLUser` | tenant | Account, grants, password, and a Secret in the same namespace |

A tenant refers to a cluster by name only and never sees the admin Secret.

## Example

This is the smallest path that creates a schema, an account, and a Secret. The sections below explain each field.

The admin Secret and the cluster live in the operator namespace. `master.mode: Detected` selects the member that is writable and has no replication source. `privilegeReplication: Replicated` means `CREATE DATABASE` and `CREATE USER` run on that master and reach `db1-2` through the binlog.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: db1-admin
  namespace: mysql-provisioning-system
stringData:
  username: operator
  password: replace-me
---
apiVersion: mysql-provisioning.tapclap.com/v1alpha1
kind: MySQLCluster
metadata:
  name: db1
  namespace: mysql-provisioning-system
spec:
  members:
    - name: db1-1
      host: db1-1.internal
    - name: db1-2
      host: db1-2.internal
  credentialsSecret:
    name: db1-admin
  privilegeReplication: Replicated
  defaultTarget: Master
  master:
    mode: Detected
```

`MySQLTenant` is also created in the operator namespace. It allows the `payments` namespace to create databases and users named `payments_*` on cluster `db1`, with the privileges listed below, and only with `target: Master`.

```yaml
apiVersion: mysql-provisioning.tapclap.com/v1alpha1
kind: MySQLTenant
metadata:
  name: payments
  namespace: mysql-provisioning-system
spec:
  namespaces: ["payments"]
  access:
    - cluster: db1
      databases:
        patterns: ["payments_*"]
      users:
        patterns: ["payments_*"]
      hosts: ["%"]
      targets: ["Master"]
      privileges: ["SELECT", "INSERT", "UPDATE", "DELETE"]
```

The tenant creates the schema and the account in its own namespace. The cluster is named, not given credentials. The operator generates the password and renders `payments-app`. `.Master` is the selected primary. `.Replica` is the first member in `spec.members` that is not that primary. If `db1-1` is the master, `.Replica` is `db1-2`.

```yaml
apiVersion: mysql-provisioning.tapclap.com/v1alpha1
kind: MySQLDatabase
metadata:
  name: payments-main
  namespace: payments
spec:
  clusterRef:
    name: db1
    namespaceFrom: OperatorNamespace
  name: payments_main
---
apiVersion: mysql-provisioning.tapclap.com/v1alpha1
kind: MySQLUser
metadata:
  name: payments-app
  namespace: payments
spec:
  clusterRef:
    name: db1
    namespaceFrom: OperatorNamespace
  username: payments_app
  authPlugin: caching_sha2_password
  requireTLS: true
  grants:
    - database: payments_main
      privileges: ["SELECT", "INSERT", "UPDATE", "DELETE"]
  secret:
    name: payments-app
    data:
      USERNAME: "{{ .Username }}"
      PASSWORD: "{{ .Password }}"
      PRIMARY_HOST: "{{ .Master.Host }}"
      REPLICA_HOST: "{{ .Replica.Host }}"
```

Deleting `MySQLDatabase` leaves `payments_main` in MySQL. Deleting `MySQLUser` runs `DROP USER` and deletes the Secret.

## Install

cert-manager must be installed before the chart. The webhook `failurePolicy` is `Fail`, so a missing certificate blocks creates and updates of these resources.

`mysql-provisioning-operator` includes the CRDs, the controller, and the validating webhook. Installing that chart is enough. `mysql-provisioning-operator-crds` contains the same CRDs and nothing else; install it first only when CRDs are managed separately. A later upgrade of the CRD chart does not change CRDs that Helm already applied from its `crds/` directory.

```bash
helm install mysql-provisioning-operator-crds \
  oci://ghcr.io/tapclap/charts/mysql-provisioning-operator-crds \
  --version 0.0.15

helm install mysql-provisioning-operator \
  oci://ghcr.io/tapclap/charts/mysql-provisioning-operator \
  --version 0.0.15 \
  --namespace mysql-provisioning-system \
  --create-namespace
```

`spec.tls` on `MySQLCluster` is a separate setting: it is how the operator itself dials MySQL.

## Register a cluster

Create the admin Secret in the operator namespace. The keys default to `username` and `password`. Set `credentialsSecret.usernameKey` and `credentialsSecret.passwordKey` to read different data keys.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: db1-admin
  namespace: mysql-provisioning-system
stringData:
  username: operator
  password: replace-me
```

To connect with TLS, add the CA as a PEM bundle. `caSecret` reads a Secret and `caConfigMap` reads a ConfigMap. Set `key` when the data is not under `ca.crt`. Only one of the two sources may be set. The bundle is added to the system trust store. Optional mutual TLS uses `tls.crt` and `tls.key` in `spec.tls.clientSecret`.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: db1-ca
  namespace: mysql-provisioning-system
data:
  ca.crt: BASE64_PEM
```

```yaml
apiVersion: mysql-provisioning.tapclap.com/v1alpha1
kind: MySQLCluster
metadata:
  name: db1
  namespace: mysql-provisioning-system
spec:
  members:
    - name: db1-1
      host: db1-1.internal
      port: 3306
  credentialsSecret:
    name: db1-admin
  tls:
    mode: Required          # Disabled | Required | SkipVerify
    caSecret:
      name: db1-ca
    serverName: db1.internal
  privilegeReplication: Replicated
  defaultTarget: Master
  master:
    mode: Detected
```

`tls.mode` defaults to `Disabled` (plain TCP). `Required` verifies the server certificate. `SkipVerify` encrypts and does not verify it. `caSecret` and `caConfigMap` are allowed only with `Required`. `serverName` is the name used for verification and SNI; when it is empty, each member host is used.

```yaml
tls:
  mode: Required
  caConfigMap:
    name: db1-ca
    key: ca.pem
```

`privilegeReplication` says whether `CREATE DATABASE` and `CREATE USER` travel through the binlog:

- `Replicated` (default): run the statement on the master and let replicas receive it. This is the normal mode. `target: All` is rejected.
- `Local`: each member is updated on its own. The operator sets `sql_log_bin=0` for that session so the statement is not written to the binlog again.

`defaultTarget` is used when a database or user omits `spec.target`. The default is `Master`.

Each member may set `attributes`, a map of strings. The operator copies it into secret templates and into `status.members` and `status.master` on `MySQLDatabase` and `MySQLUser`. A key matches `^[A-Za-z][A-Za-z0-9]{0,63}$`, so a template can read it as `{{ .Item.Attributes.publicHost }}`. A value is at most 253 characters. A member has at most 16 attributes.

```yaml
members:
  - name: db1-1
    host: db1-1.internal
    attributes:
      publicHost: db.example.com
      zone: a
```

By default the operator dials `members[].host` for probes and for CREATE DATABASE / CREATE USER. Set `--connect-host-attribute` or `CONNECT_HOST_ATTRIBUTE` (Helm: `connectHostAttribute`) to an attribute key to dial that value when the member has it; otherwise `host` is still used. Status and secret templates keep exposing `host` and the full `attributes` map. When `tls.serverName` is empty, SNI follows the dial host.

Watch the cluster until it is ready:

```bash
kubectl get mysqlcluster -n mysql-provisioning-system
```

`status.master` is the member that will receive `target: Master` statements. `status.members` records reachability, `server_id`, and which criteria each member passed.

### How the master is chosen

`master.mode: Detected` probes every member on each reconcile and keeps the member that passes `spec.master.criteria`.

`spec.master.criteria` is optional. Each field is a boolean, and the enabled checks are combined with AND. A field that is omitted defaults to `true`, so an empty `criteria` object, or no `criteria` at all, turns all three checks on. Setting a field to `false` disables only that check. All three set to `false` is rejected: at least one check must stay enabled. An unreachable member never passes.

```yaml
spec:
  master:
    mode: Detected
    criteria:
      readOnlyOff: true
      superReadOnlyOff: true
      noReplicationConfigured: true
```

| Field | Default | Passes when |
|---|---|---|
| `readOnlyOff` | `true` | `@@global.read_only = 0` |
| `superReadOnlyOff` | `true` | `@@global.super_read_only = 0` |
| `noReplicationConfigured` | `true` | The member has no replication source configured |

`noReplicationConfigured` reads `performance_schema.replication_connection_configuration`. If that table cannot be queried, the operator falls back to `SHOW REPLICA STATUS`, then `SHOW SLAVE STATUS`. A stopped replica thread still counts as configured when `SOURCE_HOST` or `MASTER_HOST` is set. If the operator cannot tell whether replication is configured, the member fails this check. A Group Replication primary has channels, so turn this field off or use `master.mode: Explicit`.

Zero matches sets condition `NoMaster`. More than one match sets `SplitBrain`. In both cases the operator skips DDL for that cycle. `status.members[].matchesCriteria` records the result of these checks for every member.

`master.mode: Explicit` uses the single member with `master: true` and does not use the criteria to choose. Exactly one member must be marked. `master: true` is forbidden in `Detected` mode. An unreachable explicit master sets `MasterUnavailable` and DDL is skipped. Status still records whether that member would have passed the criteria.

```yaml
spec:
  master:
    mode: Explicit
  members:
    - name: db1-1
      host: db1-1.internal
      master: true
    - name: db1-2
      host: db1-2.internal
```

Changing the explicit master is a change to `MySQLCluster`. Nothing is deleted from the previous member.

### Where a database and a user are created

`spec.target` is `Master` or `All`. An empty target uses the cluster `defaultTarget`. A tenant policy can restrict the allowed values.

- `Master`: execute on the selected master with the binlog enabled, so replicas receive the statement when `privilegeReplication` is `Replicated`. After a master change the next reconcile runs `CREATE ... IF NOT EXISTS` on the new master. Existing copies are left in place.
- `All`: execute on every member with `sql_log_bin=0`. A member that cannot be reached leaves the object `Degraded`; the next reconcile creates the object only where it is still missing. A new member receives existing `All` objects. `Master` objects are created there only if that member becomes the master.

Switching `Master` to `All` creates the missing copies. Switching back does not delete them.

## Allow a tenant

`MySQLTenant` is also only in the operator namespace. A namespace may match several policies; permissions are the union. No matching policy means deny. The webhook checks this on `kubectl apply`, and the controller checks again before any SQL.

```yaml
apiVersion: mysql-provisioning.tapclap.com/v1alpha1
kind: MySQLTenant
metadata:
  name: payments
  namespace: mysql-provisioning-system
spec:
  namespaces: ["payments", "payments-staging"]
  quotas:
    maxDatabases: 20
    maxUsers: 50
  access:
    - cluster: db1
      databases:
        type: Glob
        patterns: ["payments_*"]
      users:
        type: Glob
        patterns: ["payments_*"]
      hosts: ["%"]
      targets: ["Master"]
      requireTLS: Required
      privileges: ["SELECT", "INSERT", "UPDATE", "DELETE", "CREATE", "INDEX", "ALTER"]
```

The checks below apply when the database or user references a cluster in the operator namespace. `namespaceFrom: SameNamespace` does not consult `MySQLTenant`.

- the object namespace is listed in `spec.namespaces`;
- the cluster name (`clusterRef.name`, or the deprecated `spec.cluster`) appears in `access`;
- the database name matches `databases.patterns`, and the username matches `users.patterns`;
- every `grants[].database` matches those database patterns, so a grant cannot point at another tenant's schema;
- privileges are a subset of the allow-list;
- hosts are a subset of `hosts`;
- `target` is one of `targets`;
- the Secret is created only in the object's own namespace.

`type` is `Glob` (default, `*` and `?`) or `Regex` (Go RE2, matched against the whole name). A pattern is at most 256 characters. An empty `hosts` or `targets` list on an access entry allows nothing for that entry: write the values you intend to permit.

`requireTLS: Required` rejects a user with `spec.requireTLS: false`. `Optional` allows both.

Quotas count live `MySQLDatabase` and `MySQLUser` objects in the tenant namespace that reference a cluster in the operator namespace. `SameNamespace` objects are not counted. A nil quota is unlimited. If any matching policy leaves the quota unset, the result is unlimited. Otherwise the highest set limit is used.

These privileges and schemas are refused even when the allow-list is wide:

- schemas `mysql`, `sys`, `information_schema`, `performance_schema`;
- privileges `SUPER`, `FILE`, `SHUTDOWN`, `RELOAD`, `BINLOG_ADMIN`, `SYSTEM_USER`, `CONNECTION_ADMIN`, `GRANT OPTION`, `CREATE USER`.

`ALL` is allowed only on a named database that matches the tenant patterns, and only when that tenant's `privileges` list includes `ALL`. It cannot be granted on `*.*` or on `mysql`, `sys`, `information_schema`, or `performance_schema`.

`status.orphanDatabases` lists schemas that match the tenant patterns and have no `MySQLDatabase` object. The list is informational. The operator does not delete those schemas.

## Choose a cluster

A database or user sets exactly one of `spec.cluster` and `spec.clusterRef`. `spec.cluster` is still accepted. It means the `MySQLCluster` of that name in the operator namespace, and the webhook warns on create and update. New objects use `clusterRef`.

```yaml
spec:
  clusterRef:
    name: db1
    namespaceFrom: OperatorNamespace
```

`namespaceFrom` defaults to `OperatorNamespace`. The operator reads that cluster only from the operator namespace and applies `MySQLTenant`, including name, host, privilege, and quota checks.

`namespaceFrom: SameNamespace` is for a database that already lives in the application namespace, with its admin Secret beside it. Put `MySQLCluster` in that same namespace. The database and user name it with `SameNamespace`. No `MySQLTenant` is required. The operator does not fall back to the operator namespace, even when a cluster there has the same name. A cluster in the operator namespace is not opened by `SameNamespace`, and a cluster in the application namespace is not opened by `OperatorNamespace`.

```yaml
apiVersion: mysql-provisioning.tapclap.com/v1alpha1
kind: MySQLCluster
metadata:
  name: app-mysql
  namespace: shop
spec:
  members:
    - name: app-1
      host: app-mysql.shop.svc
  credentialsSecret:
    name: app-mysql-admin
  privilegeReplication: Replicated
  defaultTarget: Master
  master:
    mode: Detected
---
apiVersion: mysql-provisioning.tapclap.com/v1alpha1
kind: MySQLDatabase
metadata:
  name: shop-main
  namespace: shop
spec:
  clusterRef:
    name: app-mysql
    namespaceFrom: SameNamespace
  name: shop_main
---
apiVersion: mysql-provisioning.tapclap.com/v1alpha1
kind: MySQLUser
metadata:
  name: shop-app
  namespace: shop
spec:
  clusterRef:
    name: app-mysql
    namespaceFrom: SameNamespace
  username: shop_app
  authPlugin: caching_sha2_password
  requireTLS: true
  grants:
    - database: shop_main
      privileges: ["SELECT", "INSERT"]
  secret:
    name: shop-app
    data:
      USERNAME: "{{ .Username }}"
      PASSWORD: "{{ .Password }}"
      PRIMARY_HOST: "{{ .Master.Host }}"
```

`SameNamespace` still refuses the schemas `mysql`, `sys`, `information_schema`, and `performance_schema`, and the privileges `SUPER`, `FILE`, `SHUTDOWN`, `RELOAD`, `BINLOG_ADMIN`, `SYSTEM_USER`, `CONNECTION_ADMIN`, `GRANT OPTION`, and `CREATE USER`. It does not apply tenant allow-lists or quotas. A `MySQLTenant` created outside the operator namespace grants nothing.

## Create a database

```yaml
apiVersion: mysql-provisioning.tapclap.com/v1alpha1
kind: MySQLDatabase
metadata:
  name: payments-main
  namespace: payments
spec:
  clusterRef:
    name: db1
    namespaceFrom: OperatorNamespace
  name: payments_main
  characterSet: utf8mb3
  collation: utf8mb3_general_ci
  target: Master
```

`name` is a MySQL identifier of at most 64 characters and is immutable. `characterSet` and `collation` are immutable and are applied only in `CREATE DATABASE`. The defaults are `utf8mb3` and `utf8mb3_general_ci`. If the schema already exists with a different charset or collation, the operator leaves it unchanged and sets `CharacterSetDrift`. There is no `ALTER DATABASE`.

`status.appliedOn` lists member names where the schema is present. With `target: Master` that list is the master, because the operator writes there and replication carries the schema. `status.members` lists every cluster member with host, port, and attributes. `status.memberNames` is those names joined with commas, and `kubectl get` prints that string in the Members column. With `target: All` both lists include only the members where the schema was applied. `status.master` is the selected primary, with name, host, port, and attributes. The Master column shows its name. It is empty when no master is selected.

Deleting the object, the namespace, or the operator does not drop the schema. There is no finalizer and no flag that deletes it. The object can be deleted immediately, and the operator emits `DatabaseRetained`. Creating the object again adopts the existing schema.

## Create a user

The password is not stored in the custom resource. If the Secret has no `PASSWORD` key, the operator generates one and writes it there. Status stores a hash and the retention deadline, not the password.

```yaml
apiVersion: mysql-provisioning.tapclap.com/v1alpha1
kind: MySQLUser
metadata:
  name: payments-app
  namespace: payments
spec:
  clusterRef:
    name: db1
    namespaceFrom: OperatorNamespace
  username: payments_app
  hosts: ["%"]
  authPlugin: caching_sha2_password
  requireTLS: true
  target: Master
  maxUserConnections: 20
  password:
    retention: 24h
    generation: 1
  grants:
    - database: payments_main
      privileges: ["SELECT", "INSERT", "UPDATE", "DELETE"]
      tables: ["*"]
  secret:
    name: payments-app
    data:
      USERNAME: "{{ .Username }}"
      PASSWORD: "{{ .Password }}"
      PASSWORD_PREVIOUS: "{{ .PreviousPassword }}"
      HOSTS: "{{ .Hosts | join \",\" }}"
      PRIMARY_HOST: "{{ .Master.Host }}"
      REPLICA_HOST: "{{ .Replica.Host }}"
      DSN: "{{ .Username }}:{{ .Password }}@tcp({{ .Master.Host }}:{{ .Master.Port }})/payments_main"
    entries:
      - forEach: members
        key: "{{ .Item.Name | upper }}_HOST"
        value: "{{ .Item.Host }}"
```

`username` is immutable and at most 32 characters. Each host is a separate account. An empty `hosts` list means `%`. `authPlugin` is `caching_sha2_password` or `mysql_native_password`. If the server rejects the plugin, status records the error. The operator does not switch plugins on its own.

`usernameSuffix` appends random characters from `a-z0-9` to `username`. `length` defaults to 8. The prefix and the suffix together stay within 32 characters. The operator chooses the account name once, on the first reconcile that finds `status.username` empty, and stores it there. MySQL and the Secret template `.Username` use that recorded name. Without `usernameSuffix`, the recorded name is `username`.

Adding `usernameSuffix` to a user that already has `status.username`, or changing `length` afterwards, does not rename the account. The MySQL account, the Secret, and `.Username` stay as they are. A user created before this field existed gets `status.username` equal to `username` on the first reconcile of this operator version, so a suffix added after that reconcile has no effect.

The suffix is applied only when it is already present on the reconcile that first fills an empty `status.username`. The operator then creates an account named `username` plus the random suffix. It does not drop an older account that was created under `username` alone. `DROP USER` runs only when the `MySQLUser` is deleted, and only for the name in `status.username`.

```yaml
username: user
usernameSuffix:
  length: 8
```

`requireTLS: true` means `REQUIRE SSL`. `false` means `REQUIRE NONE`. Changing the flag runs `ALTER USER` and does not rotate the password.

Grants are reconciled from `SHOW GRANTS`: missing privileges are granted and extra ones are revoked. `USAGE` on `*.*` is ignored. A grant waits until that database exists.

`maxUserConnections` and `maxQueriesPerHour` are optional limits on the account.

`status.appliedOn` lists member names where the account was applied. With `target: Master` that list is the master. `status.members` lists every cluster member with host, port, and attributes. `status.memberNames` is those names joined with commas, and `kubectl get` prints that string in the Members column. With `target: All` both lists include only the members where the account was applied. `status.master` is the selected primary, with name, host, port, and attributes. The Master column shows its name. It is empty when no master is selected.

### Secret template

Templates use Go `text/template` and a reduced Sprig set. `env`, `expandenv`, and `getHostByName` are not available. A template cannot read other Secrets. These are the only fields:

| Field | Type | Value |
|---|---|---|
| `.Username` | string | MySQL account name. This is `spec.username`, or `spec.username` plus the random suffix recorded in `status.username` |
| `.Password` | string | Current password |
| `.PreviousPassword` | string | Retained password, or empty when there is none |
| `.Hosts` | list of strings | `spec.hosts`. Empty spec means one entry, `%` |
| `.Plugin` | string | `spec.authPlugin` |
| `.Cluster` | string | MySQLCluster name from `spec.clusterRef.name`, or from the deprecated `spec.cluster` |
| `.Databases` | list of strings | Database names from `spec.grants`, in spec order |
| `.Master` | object | Selected master. Empty when no master is selected |
| `.Replica` | object | One member that is not the selected master: the first such member in `spec.members`. Empty when no master is selected, or when the master is the only member |
| `.Members` | list of objects | Every member of the cluster, in `spec.members` order |
| `.Item` | object | Current member inside `entries[].forEach`. Empty outside `entries` |

`.Master`, `.Replica`, `.Members`, and `.Item` have the same fields:

| Field | Type | Value |
|---|---|---|
| `.Name` | string | `MySQLCluster.spec.members[].name` |
| `.Host` | string | Member host |
| `.Port` | number | Member port. `3306` when the cluster omits it |
| `.Index` | number | 1-based position in `spec.members` |
| `.Attributes` | map of strings | `MySQLCluster.spec.members[].attributes`. Nil when the member sets none. A missing key fails the render |

`PASSWORD` and `PASSWORD_PREVIOUS` are reserved. The operator sets them after rendering, so a template cannot replace the password with something else. `entries` repeats a key and value for each cluster member. `forEach` supports only `members`, and `.Item` is that member. Rendered keys must match `[A-Za-z0-9_.-]+`. An empty rendered value is omitted.

The Secret is created in the same namespace as the `MySQLUser`, with an owner reference. The operator does not watch Secrets. A hand edit of `PASSWORD`, and the moment a retained password should be discarded, are picked up on the next reconcile: the sooner of one minute, the retention deadline, and `rotateEvery`. A change to the `MySQLUser` spec is reconciled immediately.

### Password rotation

MySQL keeps at most two passwords. The operator uses `ALTER USER ... RETAIN CURRENT PASSWORD` and later `DISCARD OLD PASSWORD`. There is no path that replaces a password instantly.

`spec.password.retention` is how long the previous password stays valid. The default is `24h`. The minimum is `5m`. During that window the Secret contains `PASSWORD` (new) and `PASSWORD_PREVIOUS` (old). The discard time is stored on the Secret as `mysql-provisioning.tapclap.com/previous-discard-after` and copied to `status.password.retainedUntil`. The annotation survives a lost status.

Rotation starts for one of two reasons:

- `spec.password.generation` increases. The operator rotates once for that value and records it in `status.password.generation`. This is the GitOps trigger.
- `spec.password.rotateEvery` elapses. An empty value means manual rotation only. The interval must be longer than `retention`, because a new rotation cannot start while the previous password is still retained (`RotationInProgress`).

Editing the `PASSWORD` key by hand is also a rotation and retains the current password when the server supports it. Writing back the value the operator already stored does not rotate. If the server is older than MySQL 8.0.14, rotation does not start (`PasswordRetentionUnsupported`) and the current password stays.

### Deleting a user

The object has finalizer `mysql-provisioning.tapclap.com/user-cleanup`. Deleting it runs `DROP USER` for each managed `user@host` on the same targets used to create the account, then deletes the Secret. While MySQL cannot be reached, the finalizer keeps the object. If the `MySQLCluster` itself is gone, the operator drops the finalizer, emits `ClusterMissing`, and leaves the accounts in place so the namespace can be deleted.

## Status

`Ready` is `True` when the object is fully applied.

| Condition | Meaning |
|---|---|
| `Applied` | The required statements have been executed |
| `Authorized` | A tenant policy allows the object |
| `Degraded` | At least one required member failed |
| `CharacterSetDrift` | An existing schema charset or collation differs from spec |
| `GrantsDrift` | Grants could not be converged |
| `SecretSynced` | The application Secret matches the template |
| `NoMaster` | No member passed the master criteria |
| `SplitBrain` | More than one member looks like the master |
| `MasterUnavailable` | The explicit master cannot be dialed |
| `RotationInProgress` | A previous password is still retained |
| `PasswordRetentionUnsupported` | The server cannot keep two passwords |

Passwords are not written to status, events, or logs.
