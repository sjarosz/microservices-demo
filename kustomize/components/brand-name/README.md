# Change the firm's name

The site calls itself **Cymbal Investments**. To use another fictional name, set the `BRAND_NAME` environment variable of `frontend`.

Edit the value in [kustomization.yaml](kustomization.yaml), then from the `kustomize/` folder run:

```bash
kustomize edit add component components/brand-name
kubectl apply -k .
```

With Helm, set `frontend.brandName`.
