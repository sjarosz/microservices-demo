## Product Requirements

This document contains a list of requirements that every change made to this repository should meet.
Every change must:
1. Preserve the golden user journey taken by Kubernetes beginners.
1. Preserve the simplicity of demos.
1. Preserve the simplicity of the GKE quickstart.

These requirements are about the default deployment (default configuration) of Cymbal Investments.
Changes that will violate any of these rules should not be built into the default configuration of Cymbal Investments.
Such changes should be opt-in only — ideally, as a [Kustomize Component](https://github.com/GoogleCloudPlatform/microservices-demo/tree/main/kustomize) if they align with the [purpose of Cymbal Investments](/docs/purpose.md).

### 1. Preserve the golden user journey taken by Kubernetes beginners

The following statement about Cymbal Investments should always be true:

> A user outside of Google can deploy Cymbal Investments's default configuration on a [_kind_ Kubernetes cluster](https://kind.sigs.k8s.io/).

This statement describes the golden user journey that we expect new Kubernetes users to take while onboarding to Cymbal Investments.

Being able to run Cymbal Investments on a _kind_ cluster ensures that Cymbal Investments is free and cloud-agnostic. This is aligned with [Google's mission](https://about.google/) of making information universally accessible and useful. To be specific, Cymbal Investments should be useful and accessible to developers that are new to Kubernetes.

### 2. Preserve the simplicity of demos

New changes should not complicate the primary user journey showcased in live demos and tutorials.

Today, the primary user journey is as follows:
1. Visit Cymbal Investments on a web browser.
2. Select a fund from the homepage and add it to the proposal.
3. The form is pre-populated with placeholder data (e.g. the bank account).
4. The client invests and sees a confirmation.

### 3. Preserve the simplicity of the GKE quickstart

New changes should not add additional complexity in the [main Cymbal Investments quickstart](https://github.com/GoogleCloudPlatform/microservices-demo#quickstart-gke).

In particular, new changes should not add extra required steps or additional required tools in that quickstart.

Ideally, extensions to Cymbal Investments's default functionality (such as a new microservice or a new cloud service integration) should be added as a [Kustomize Component](https://github.com/GoogleCloudPlatform/microservices-demo/tree/main/kustomize/components) which users can optionally opt into.
