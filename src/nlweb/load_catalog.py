"""Loads the shop's product catalog into NLWeb's store as Schema.org Products.

Reads the stock productcatalogservice's products.json (copied into the image, the service itself is untouched) and
hands NLWeb's own loader one "URL <tab> JSON" line per product. Run as a Job after NLWeb's store is up:
    python /app/load_catalog.py            site name and public URL from NLWEB_SITE and PUBLIC_URL
"""
import json
import os
import subprocess
import sys
import tempfile

SITE = os.environ.get("NLWEB_SITE", "boutique")
PUBLIC = os.environ.get("PUBLIC_URL", "http://localhost:8080").rstrip("/")
CATALOG = os.environ.get("CATALOG_FILE", "/app/catalog/products.json")


def product(p):
    price = p["priceUsd"]
    url = f"{PUBLIC}/product/{p['id']}"
    return url, {
        "@context": "https://schema.org", "@type": "Product", "@id": url, "url": url, "sku": p["id"],
        "name": p["name"], "description": p["description"], "image": PUBLIC + p["picture"],
        "category": p.get("categories", []),
        "offers": {"@type": "Offer", "price": f"{price.get('units', 0) + price.get('nanos', 0) / 1e9:.2f}",
                   "priceCurrency": price["currencyCode"], "availability": "https://schema.org/InStock", "url": url},
    }


def main():
    products = json.load(open(CATALOG))["products"]
    with tempfile.NamedTemporaryFile("w", suffix=".txt", delete=False) as f:
        for p in products:
            url, item = product(p)
            f.write(url + "\t" + json.dumps(item) + "\n")
    print(f"loading {len(products)} products as site '{SITE}'", flush=True)
    done = subprocess.run([sys.executable, "-m", "data_loading.db_load", "--delete-site", f.name, SITE],
                          cwd="/app/AskAgent/python")
    sys.exit(done.returncode)


if __name__ == "__main__":
    main()
