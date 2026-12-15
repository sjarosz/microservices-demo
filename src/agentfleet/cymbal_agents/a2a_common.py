"""What the fleet's A2A agents share: their cards, serving them, and calling one another."""

import logging
from dataclasses import dataclass

import httpx
import uvicorn
from a2a.client import ClientCallContext, ClientConfig, ClientFactory
from a2a.server.agent_execution import AgentExecutor
from a2a.server.request_handlers import DefaultRequestHandler
from a2a.server.routes import create_agent_card_routes, create_jsonrpc_routes
from a2a.server.tasks import InMemoryTaskStore
from a2a.types.a2a_pb2 import (AgentCapabilities, AgentCard, AgentInterface, AgentProvider, AgentSkill,
                               HTTPAuthSecurityScheme, Message, Part, Role, SecurityRequirement, SecurityScheme,
                               SendMessageRequest, StringList, TaskState)
from google.protobuf.json_format import MessageToDict
from starlette.applications import Starlette
from starlette.responses import PlainTextResponse
from starlette.routing import Route

from .tokens import Workload

log = logging.getLogger(__name__)


def card(name: str, description: str, url: str, skills: list[AgentSkill]) -> AgentCard:
    """An agent card. Every agent takes a bearer token from AIC: the client's, when they've signed in."""
    return AgentCard(
        name=name, description=description, version="0.1.0",
        provider=AgentProvider(organization="Cymbal Investments", url="https://cymbal-investments.example"),
        supported_interfaces=[AgentInterface(url=url, protocol_binding="JSONRPC", protocol_version="1.0")],
        capabilities=AgentCapabilities(streaming=False, push_notifications=False),
        security_schemes={"aic": SecurityScheme(http_auth_security_scheme=HTTPAuthSecurityScheme(
            scheme="bearer", bearer_format="JWT", description="An access token from Cymbal's AIC, for the client"))},
        security_requirements=[SecurityRequirement(schemes={"aic": StringList()})],
        default_input_modes=["text/plain", "application/json"], default_output_modes=["text/plain"],
        skills=skills)


def app(executor: AgentExecutor, agent_card: AgentCard) -> Starlette:
    handler = DefaultRequestHandler(agent_executor=executor, task_store=InMemoryTaskStore(), agent_card=agent_card)
    routes = create_agent_card_routes(agent_card) + create_jsonrpc_routes(handler, "/")
    routes.append(Route("/healthz", lambda _: PlainTextResponse("ok")))
    return Starlette(routes=routes)


def serve(executor: AgentExecutor, agent_card: AgentCard, port: int) -> None:
    uvicorn.run(app(executor, agent_card), host="0.0.0.0", port=port, log_level="warning")


@dataclass
class Reply:
    state: str  # completed, auth-required, input-required, failed, ...
    text: str
    scope: str  # the scopes the client has to approve, when state is auth-required


STATES = {TaskState.TASK_STATE_COMPLETED: "completed", TaskState.TASK_STATE_AUTH_REQUIRED: "auth-required",
          TaskState.TASK_STATE_INPUT_REQUIRED: "input-required", TaskState.TASK_STATE_FAILED: "failed",
          TaskState.TASK_STATE_REJECTED: "rejected", TaskState.TASK_STATE_CANCELED: "canceled"}


class Peer:
    """Another agent in the fleet, reached over A2A (JSON-RPC). Without a client's token, this agent sends its own
    workload token, if it has one: through the Privilege gateway every call needs a token, the card's too."""

    def __init__(self, url: str, http: httpx.AsyncClient | None = None, workload: Workload | None = None):
        self.url, self.http = url, http  # without one, the peer opens its own on first use, in the running loop
        self.workload = workload or Workload()
        self.client = None

    async def send(self, text: str, context_id: str, message_id: str, token: str = "",
                   metadata: dict | None = None) -> Reply:
        if self.client is None:
            self.http = self.http or httpx.AsyncClient(timeout=300)
            factory = ClientFactory(ClientConfig(streaming=False, httpx_client=self.http))
            own = self.workload.token()
            self.client = await factory.create_from_url(
                self.url, resolver_http_kwargs={"headers": {"Authorization": "Bearer " + own}} if own else None)
        msg = Message(message_id=message_id, context_id=context_id, role=Role.ROLE_USER, parts=[Part(text=text)])
        if metadata:
            msg.metadata.update(metadata)
        token = token or self.workload.token()
        headers = {"Authorization": "Bearer " + token} if token else {}
        reply = Reply("failed", "", "")
        async for r in self.client.send_message(SendMessageRequest(message=msg),
                                                context=ClientCallContext(service_parameters=headers, timeout=300)):
            if r.HasField("task"):
                status = r.task.status
                meta = MessageToDict(status.message.metadata) if status.HasField("message") else {}
                text = "\n".join(p.text for p in status.message.parts if p.text)
                reply = Reply(STATES.get(status.state, "working"), text, str(meta.get("scope", "")))
            elif r.HasField("message"):
                reply = Reply("completed", "\n".join(p.text for p in r.message.parts if p.text), "")
        return reply


def skill(id: str, name: str, description: str, examples: list[str]) -> AgentSkill:
    return AgentSkill(id=id, name=name, description=description, tags=[id], examples=examples)
