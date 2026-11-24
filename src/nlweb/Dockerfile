# NLWeb (github.com/nlweb-ai/NLWeb, MIT), the reference server, at a pinned commit: upstream publishes no image and
# no releases. Build from the repository root, because the product catalog is read from the stock service's file:
#   docker build -f src/nlweb/Dockerfile -t <image> .
# No key or secret goes into the image. At run time the server needs QDRANT_URL and OPENAI_BASE_URL (the llmmeter
# service, which holds the provider's key); OPENAI_API_KEY can be any placeholder.
FROM python:3.12-slim AS source
ARG NLWEB_COMMIT=b423f15
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates && rm -rf /var/lib/apt/lists/*
RUN git clone https://github.com/nlweb-ai/NLWeb.git /nlweb && cd /nlweb && git checkout -q ${NLWEB_COMMIT}

FROM python:3.12-slim
ENV PYTHONUNBUFFERED=1 NLWEB_CONFIG_DIR=/app/config
WORKDIR /app
COPY --from=source /nlweb/AskAgent/python/requirements.txt /tmp/requirements.txt
RUN pip install --no-cache-dir -r /tmp/requirements.txt
COPY --from=source /nlweb/AskAgent /app/AskAgent
COPY --from=source /nlweb/config /app/config
COPY --from=source /nlweb/static /app/static
COPY --from=source /nlweb/LICENSE /app/LICENSE
COPY src/nlweb/configure.py src/nlweb/load_catalog.py /app/
COPY src/productcatalogservice/products.json /app/catalog/products.json
RUN python /app/configure.py /app/config && useradd -u 1000 -m nlweb && mkdir -p /app/AskAgent/python/logs /app/AskAgent/data \
    && chown -R 1000:1000 /app/AskAgent /app/config
USER 1000
WORKDIR /app/AskAgent/python
EXPOSE 8000
CMD ["python", "app-aiohttp.py"]
