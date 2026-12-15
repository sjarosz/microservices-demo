#!/bin/bash -eu
# Generates the gRPC stubs the invest MCP server uses to reach Cymbal's services.
python -m grpc_tools.protoc -I../../protos --python_out=. --grpc_python_out=. ../../protos/demo.proto
