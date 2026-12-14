// Copyright 2018 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

const path = require('path');
const grpc = require('@grpc/grpc-js');
const protoLoader = require('@grpc/proto-loader');

const debit = require('./debit');

const logger = require('./logger')

class FundingServer {
  constructor(protoRoot, port = FundingServer.PORT) {
    this.port = port;

    this.packages = {
      investments: this.loadProto(path.join(protoRoot, 'demo.proto')),
      health: this.loadProto(path.join(protoRoot, 'grpc/health/v1/health.proto'))
    };

    this.server = new grpc.Server();
    this.loadAllProtos(protoRoot);
  }

  /**
   * Handler for FundingService.DebitAccount.
   * @param {*} call  { DebitAccountRequest }
   * @param {*} callback  fn(err, DebitAccountResponse)
   */
  static DebitAccountHandler(call, callback) {
    try {
      // The request holds bank account details, so it is not logged.
      logger.info('FundingService#DebitAccount invoked');
      const response = debit(call.request);
      callback(null, response);
    } catch (err) {
      logger.warn(`FundingService#DebitAccount refused: ${err.message}`);
      callback(err);
    }
  }

  static CheckHandler(call, callback) {
    callback(null, { status: 'SERVING' });
  }


  listen() {
    const server = this.server 
    const port = this.port
    server.bindAsync(
      `[::]:${port}`,
      grpc.ServerCredentials.createInsecure(),
      function () {
        logger.info(`FundingService gRPC server started on port ${port}`);
        server.start();
      }
    );
  }

  loadProto(path) {
    const packageDefinition = protoLoader.loadSync(
      path,
      {
        keepCase: true,
        longs: String,
        enums: String,
        defaults: true,
        oneofs: true
      }
    );
    return grpc.loadPackageDefinition(packageDefinition);
  }

  loadAllProtos(protoRoot) {
    const investmentsPackage = this.packages.investments.cymbalinvestments;
    const healthPackage = this.packages.health.grpc.health.v1;

    this.server.addService(
      investmentsPackage.FundingService.service,
      {
        debitAccount: FundingServer.DebitAccountHandler.bind(this)
      }
    );

    this.server.addService(
      healthPackage.Health.service,
      {
        check: FundingServer.CheckHandler.bind(this)
      }
    );
  }
}

FundingServer.PORT = process.env.PORT;

module.exports = FundingServer;
