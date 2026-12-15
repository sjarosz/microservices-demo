# One image for the whole agent fleet: both MCP servers, the concierge and the three specialists.
# The role is the container's argument: mcp-account, mcp-invest, concierge, account, markets or trading.
FROM python:3.14.7-slim@sha256:51dafde81dbdb6ebde285137a295cf18a47ca95234fe388a343719cb97305b3d

ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 \
    OTEL_INSTRUMENTATION_A2A_SDK_ENABLED=false
WORKDIR /agentfleet
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY demo_pb2.py demo_pb2_grpc.py ./
COPY cymbal_agents ./cymbal_agents

RUN useradd --uid 10001 --no-create-home fleet
USER 10001
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["python", "-m", "cymbal_agents"]
