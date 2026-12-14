/*
 * Copyright 2018, Google LLC.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package cymbalinvestments;

import cymbalinvestments.Demo.Insight;
import cymbalinvestments.Demo.InsightRequest;
import cymbalinvestments.Demo.InsightResponse;
import io.grpc.ManagedChannel;
import io.grpc.ManagedChannelBuilder;
import io.grpc.StatusRuntimeException;
import java.util.concurrent.TimeUnit;
import javax.annotation.Nullable;
import org.apache.logging.log4j.Level;
import org.apache.logging.log4j.LogManager;
import org.apache.logging.log4j.Logger;

/** A simple client that requests insights from the Insight Service. */
public class InsightServiceClient {

  private static final Logger logger = LogManager.getLogger(InsightServiceClient.class);

  private final ManagedChannel channel;
  private final cymbalinvestments.InsightServiceGrpc.InsightServiceBlockingStub blockingStub;

  /** Construct client connecting to Insight Service at {@code host:port}. */
  private InsightServiceClient(String host, int port) {
    this(
        ManagedChannelBuilder.forAddress(host, port)
            // Channels are secure by default (via SSL/TLS). For the example we disable TLS to avoid
            // needing certificates.
            .usePlaintext()
            .build());
  }

  /** Construct client for accessing RouteGuide server using the existing channel. */
  private InsightServiceClient(ManagedChannel channel) {
    this.channel = channel;
    blockingStub = cymbalinvestments.InsightServiceGrpc.newBlockingStub(channel);
  }

  private void shutdown() throws InterruptedException {
    channel.shutdown().awaitTermination(5, TimeUnit.SECONDS);
  }

  /** Get insights from Server. */
  public void getInsights(String contextKey) {
    logger.info("Get insights with context " + contextKey + " ...");
    InsightRequest request = InsightRequest.newBuilder().addContextKeys(contextKey).build();
    InsightResponse response;

    try {
      response = blockingStub.getInsights(request);
    } catch (StatusRuntimeException e) {
      logger.log(Level.WARN, "RPC failed: " + e.getStatus());
      return;
    } 
    for (Insight insights : response.getInsightsList()) {
      logger.info("Insight: " + insights.getText());
    }
  }

  private static int getPortOrDefaultFromArgs(String[] args) {
    int portNumber = 9555;
    if (2 < args.length) {
      try {
        portNumber = Integer.parseInt(args[2]);
      } catch (NumberFormatException e) {
        logger.warn(String.format("Port %s is invalid, use default port %d.", args[2], 9555));
      }
    }
    return portNumber;
  }

  private static String getStringOrDefaultFromArgs(
      String[] args, int index, @Nullable String defaultString) {
    String s = defaultString;
    if (index < args.length) {
      s = args[index];
    }
    return s;
  }

  /**
   * Insight Service Client main. If provided, the first element of {@code args} is the context key to
   * get the insights from the Insight Service
   */
  public static void main(String[] args) throws InterruptedException {
    // Add final keyword to pass checkStyle.
    final String contextKeys = getStringOrDefaultFromArgs(args, 0, "camera");
    final String host = getStringOrDefaultFromArgs(args, 1, "localhost");
    final int serverPort = getPortOrDefaultFromArgs(args);

    InsightServiceClient client = new InsightServiceClient(host, serverPort);
    try {
      client.getInsights(contextKeys);
    } finally {
      client.shutdown();
    }

    logger.info("Exiting InsightServiceClient...");
  }
}
