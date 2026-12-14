# Helm chart for Cymbal Investments

If you'd like to deploy Cymbal Investments via its Helm chart, you could leverage the following instructions.

**Warning:** Cymbal Investments's Helm chart is currently experimental. If you have feedback or run into issues, let us know inside [GitHub Issue #1319](https://github.com/GoogleCloudPlatform/microservices-demo/issues/1319) or by creating a [new GitHub Issue](https://github.com/GoogleCloudPlatform/microservices-demo/issues/new/choose).

Deploy the default setup of Cymbal Investments:
```sh
helm upgrade cymbalinvestments ./helm-chart \
    --install
```

Deploy advanced scenario of Cymbal Investments:
```sh
helm upgrade cymbalinvestments ./helm-chart \
    --install \
    --create-namespace \
    --set images.repository=us-docker.pkg.dev/my-project/microservices-demo \
    --set frontend.externalService=false \
    --set redis.create=false \
    --set proposalservice.database.type=spanner \
    --set proposalservice.database.connectionString=projects/my-project/instances/cymbalinvestments/databases/proposals \
    --set serviceAccounts.create=true \
    --set authorizationPolicies.create=true \
    --set networkPolicies.create=true \
    --set sidecars.create=true \
    --set frontend.virtualService.create=true \
    --set 'serviceAccounts.annotations.iam\.gke\.io/gcp-service-account=spanner-db-user@my-project.iam.gserviceaccount.com' \
    --set serviceAccounts.annotationsOnlyForProposalservice=true \
    -n cymbalinvestments
```

For the full list of configurations, see [values.yaml](./values.yaml).

You could also find advanced scenarios with these blogs below:
- [Cymbal Investments sample’s Helm chart, to simplify the setup of advanced and secured scenarios with Service Mesh and GitOps](https://medium.com/google-cloud/246119e46d53)
- [gRPC health probes with Kubernetes 1.24+](https://medium.com/google-cloud/b5bd26253a4c)
- [Use Google Cloud Spanner with the Cymbal Investments sample](https://medium.com/google-cloud/f7248e077339)