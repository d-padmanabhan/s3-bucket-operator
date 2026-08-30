# s3-bucket-operator

Kubernetes controller (Kubebuilder + Go) that manages **AWS S3 buckets** via a CustomResourceDefinition:

- **`apiVersion`**: `aws.techfueled.dev/v1alpha1`
- **`kind`**: `S3Bucket`

## High-level controller flow

- **Bootstrap**: `kubebuilder init` + `kubebuilder create api`
- **Define API**: Spec (desired) + Status (observed) in `api/v1alpha1/`
- **Generate**: `make generate` + `make manifests`
- **Reconcile**: fetch → decide → act → update status (idempotent control loop)
- **Run**: `make install` + `make run` (local) or `make deploy` (in-cluster)

## API shape

The `S3Bucket` spec currently supports:

- `spec.bucketName` (required)
- `spec.region` (required)
- `spec.targetAWSAccountID` (required and immutable)
- `spec.versioning` (optional)
- `spec.tags` (optional)
- `spec.forceDelete` (optional; empties bucket before delete)

Samples live in `config/samples/`.

## Concepts

If you’re new to operators/Kubebuilder terms, see `docs/concepts.md`.

## Architecture

![Hand-drawn architecture and reconcile-flow diagram for the S3 bucket operator](docs/images/s3-bucket-operator-architecture.svg)

## Project structure and Go flow

![Project folders, Go execution flow, and finalizer lifecycle](docs/images/project-structure-and-go-flow.svg)

- [`cmd/`](cmd/) is the program entrance. It reads flags, loads AWS configuration, and wires dependencies.
- [`api/v1alpha1/`](api/v1alpha1/) defines the `S3Bucket` spec, status, validation, and registration.
- [`internal/controller/`](internal/controller/) contains reconciliation, finalizer, status, and Amazon S3 logic.
- [`internal/awsclient/`](internal/awsclient/) checks the allowlist, assumes the fixed role, and caches credentials.
- [`config/crd/`](config/crd/) contains CRD Kustomize configuration.
- [`config/crd/bases/`](config/crd/bases/) contains the generated schema.
- [`config/manager/`](config/manager/) contains the controller Deployment and runtime flags.
- [`config/rbac/`](config/rbac/) defines the ServiceAccount and Kubernetes permissions.
- [`config/samples/`](config/samples/) contains an example `S3Bucket`.
- [`config/default/`](config/default/) combines deployable resources with Kustomize.
- [`config/network-policy/`](config/network-policy/) contains optional network controls.
- [`config/prometheus/`](config/prometheus/) contains optional monitoring resources.
- [`docs/`](docs/) contains explanations; [`docs/images/`](docs/images/) contains editable SVG diagrams.
- [`test/e2e/`](test/e2e/) contains cluster-level tests; [`test/utils/`](test/utils/) contains test support code.
- [`hack/`](hack/) contains code-generation support files.
- [`.devcontainer/`](.devcontainer/) defines the reproducible local development container and its setup script.
- [`.github/`](.github/) contains contribution policy and repository automation.
- [`.github/workflows/`](.github/workflows/) contains CI definitions for tests, lint, pre-commit, and end-to-end checks.
- [`bin/`](bin/) contains generated local tools and build output; it is not application source.
- [`.git/`](.git/) is Git's local version database; [`.agent/`](.agent/) contains local audit evidence.

The main Go path is:

1. [`cmd/main.go`](cmd/main.go) parses configuration and creates dependencies.
2. The controller-runtime manager watches `S3Bucket` resources.
3. [`S3BucketReconciler`][reconciler] fetches a resource and chooses normal or deletion reconciliation.
4. [`CrossAccountS3ClientFactory`][client-factory] validates the account and returns an authenticated client.
5. Normal reconciliation adds a missing finalizer and returns before making an Amazon S3 change.
6. The next event calls Amazon S3 with `ExpectedBucketOwner` bound to `spec.targetAWSAccountID`.
7. The reconciler updates status, or removes the existing finalizer after successful deletion cleanup.

[reconciler]: internal/controller/s3bucket_controller.go
[client-factory]: internal/awsclient/cross_account_s3_client_factory.go

## Cross-account authentication on EKS

The controller starts with EKS Pod Identity credentials.

It then assumes `arn:aws:iam::<spec.targetAWSAccountID>:role/tfc-automation-role` before calling Amazon S3.

The AWS SDK uses temporary credentials; no static access keys are required.

> [!NOTE]
> Target role derivation currently supports the commercial `aws` partition.

Associate the controller ServiceAccount in `s3-bucket-operator-system` with a source EKS Pod Identity role.

Its trust policy must permit `pods.eks.amazonaws.com` to call `sts:AssumeRole` and `sts:TagSession`.

Configure the controller with the exact target accounts it may access:

```yaml
args:
  - --allowed-target-aws-account-ids=111122223333,444455556666
```

An empty allowlist denies all target accounts.

Each 12-digit account ID in an `S3Bucket` resource must also appear in this allowlist.

Applicable Amazon S3 requests also set `ExpectedBucketOwner` to the target account ID.

> [!WARNING]
> Keep an account allowlisted until every `S3Bucket` targeting it has been deleted.
> Removing it earlier leaves affected resources in `Terminating` with their finalizer intact.

The source EKS Pod Identity role needs `sts:AssumeRole` only for the fixed role in approved accounts:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "sts:AssumeRole",
        "sts:TagSession"
      ],
      "Resource": [
        "arn:aws:iam::111122223333:role/tfc-automation-role",
        "arn:aws:iam::444455556666:role/tfc-automation-role"
      ]
    }
  ]
}
```

Each target account role must trust the exact source role.

Restrict the trust further with transitive EKS Pod Identity session tags:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Principal": {
        "AWS": "arn:aws:iam::000011112222:role/s3-bucket-operator-pod-role"
      },
      "Action": [
        "sts:AssumeRole",
        "sts:TagSession"
      ],
      "Condition": {
        "StringEquals": {
          "aws:PrincipalTag/kubernetes-namespace": "s3-bucket-operator-system",
          "aws:PrincipalTag/kubernetes-service-account": "s3-bucket-operator-controller-manager"
        }
      }
    }
  ]
}
```

Attach least-privilege Amazon S3 permissions to `tfc-automation-role`.

Scope bucket ARNs to the naming prefixes the operator may manage:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "s3:CreateBucket",
        "s3:DeleteBucket",
        "s3:ListBucket",
        "s3:ListBucketVersions",
        "s3:GetBucketVersioning",
        "s3:PutBucketVersioning",
        "s3:PutBucketTagging",
        "s3:DeleteBucketTagging"
      ],
      "Resource": "arn:aws:s3:::acme-*"
    },
    {
      "Effect": "Allow",
      "Action": [
        "s3:DeleteObject",
        "s3:DeleteObjectVersion"
      ],
      "Resource": "arn:aws:s3:::acme-*/*"
    }
  ]
}
```

See [AWS role-chaining guidance][aws-role-chaining].

[aws-role-chaining]: https://docs.aws.amazon.com/eks/latest/userguide/pod-id-assign-target-role.html

### Upgrade and rollback safety

`spec.targetAWSAccountID` is required for new resources.

Kubernetes does not retroactively validate stored resources when a CRD schema changes.

Use this rollout order when upgrading an existing installation:

1. Scale the existing controller Deployment to zero.
2. Apply the new CRD.
3. Patch every existing `S3Bucket` with its intended `spec.targetAWSAccountID`.
4. Configure the controller account allowlist and IAM role chain.
5. Deploy the new controller.
6. Verify each resource reaches `Ready` in the intended target account.

Do not start the new controller until existing resources are backfilled.

An old resource with a finalizer and no target account cannot complete deletion under the new controller.

Do not roll back only the controller binary.

The previous controller uses source-role credentials directly and could act in the wrong account.

For rollback, first scale the controller to zero and preserve the CRD plus `targetAWSAccountID` data.

Resume reconciliation only with a controller release that retains cross-account semantics.

## Why finalizers matter

In plain language, a finalizer is a **"do not delete this record yet" note** attached to a Kubernetes resource.

The `S3Bucket` object is only a Kubernetes record. The actual bucket exists separately in Amazon S3.

When the object is deleted:

1. Kubernetes marks the object as `Terminating`, but keeps it while the finalizer exists.
2. The controller reads the remaining object and deletes the real Amazon S3 bucket.
3. If cleanup fails, the object remains so the controller can retry safely.
4. After cleanup succeeds, the controller removes the finalizer.
5. Kubernetes then deletes the `S3Bucket` object.

Without the finalizer, Kubernetes could delete its record immediately.

The real bucket could remain in Amazon S3 with no managed resource left to identify or clean it up.

> [!IMPORTANT]
> If `forceDelete` is false and the bucket is not empty, deletion can fail.
> The resource remains in `Terminating` until the bucket is emptied or `forceDelete` is enabled.

## Install the CRD on a cluster

> [!IMPORTANT]
> Installing the CRD only enables the Kubernetes API type (`S3Bucket`). It does
> not run the controller. If you apply `S3Bucket` objects without a running
> controller, nothing will reconcile them.

### Prerequisites

- `kubectl` configured to point at your cluster
- `go` and `make` (for the `make install` workflow)

### Install

From the repo root:

```sh
make manifests
make install
```

### Verify the CRD is installed

```sh
kubectl get crd | grep -E '^s3buckets\\.aws\\.techfueled\\.dev'
kubectl api-resources | grep -i s3bucket
```

### Apply an example `S3Bucket`

```sh
kubectl apply -k config/samples/
kubectl get s3buckets
```

### Uninstall

```sh
make uninstall
```

## Local development

Generate CRDs/manifests after changing API markers:

```sh
make generate
make manifests
```

Run against your current kubeconfig context (out-of-cluster):

```sh
make install
make run
```

Apply the sample CR:

```sh
kubectl apply -k config/samples/
```

## Build & deploy

```sh
make docker-build docker-push IMG=<some-registry>/s3-bucket-operator:tag
make deploy IMG=<some-registry>/s3-bucket-operator:tag
```

## Tests

```sh
make test
```

## License

Apache 2.0 (see headers in source files).
