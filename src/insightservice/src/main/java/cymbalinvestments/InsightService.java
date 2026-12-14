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

import com.google.common.collect.ImmutableListMultimap;
import com.google.common.collect.ImmutableMap;
import com.google.common.collect.Iterables;
import cymbalinvestments.Demo.Insight;
import cymbalinvestments.Demo.InsightRequest;
import cymbalinvestments.Demo.InsightResponse;
import io.grpc.Server;
import io.grpc.ServerBuilder;
import io.grpc.StatusRuntimeException;
import io.grpc.health.v1.HealthCheckResponse.ServingStatus;
import io.grpc.services.*;
import io.grpc.stub.StreamObserver;
import java.io.IOException;
import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Random;
import java.util.concurrent.TimeUnit;
import org.apache.logging.log4j.Level;
import org.apache.logging.log4j.LogManager;
import org.apache.logging.log4j.Logger;

public final class InsightService {

  private static final Logger logger = LogManager.getLogger(InsightService.class);

  @SuppressWarnings("FieldCanBeLocal")
  private static int MAX_INSIGHTS_TO_SERVE = 2;

  private Server server;
  private HealthStatusManager healthMgr;

  private static final InsightService service = new InsightService();

  private void start() throws IOException {
    int port = Integer.parseInt(System.getenv().getOrDefault("PORT", "9555"));
    healthMgr = new HealthStatusManager();

    server =
        ServerBuilder.forPort(port)
            .addService(new InsightServiceImpl())
            .addService(healthMgr.getHealthService())
            .build()
            .start();
    logger.info("Insight Service started, listening on " + port);
    Runtime.getRuntime()
        .addShutdownHook(
            new Thread(
                () -> {
                  // Use stderr here since the logger may have been reset by its JVM shutdown hook.
                  System.err.println(
                      "*** shutting down gRPC insights server since JVM is shutting down");
                  InsightService.this.stop();
                  System.err.println("*** server shut down");
                }));
    healthMgr.setStatus("", ServingStatus.SERVING);
  }

  private void stop() {
    if (server != null) {
      healthMgr.clearStatus("");
      server.shutdown();
    }
  }

  private static class InsightServiceImpl extends cymbalinvestments.InsightServiceGrpc.InsightServiceImplBase {

    /**
     * Retrieves insights based on context provided in the request {@code InsightRequest}.
     *
     * @param req the request containing context.
     * @param responseObserver the stream observer which gets notified with the value of {@code
     *     InsightResponse}
     */
    @Override
    public void getInsights(InsightRequest req, StreamObserver<InsightResponse> responseObserver) {
      InsightService service = InsightService.getInstance();
      try {
        List<Insight> allInsights = new ArrayList<>();
        logger.info("received insight request (context_words=" + req.getContextKeysList() + ")");
        if (req.getContextKeysCount() > 0) {
          for (int i = 0; i < req.getContextKeysCount(); i++) {
            Collection<Insight> insights = service.getInsightsByCategory(req.getContextKeys(i));
            allInsights.addAll(insights);
          }
        } else {
          allInsights = service.getRandomInsights();
        }
        if (allInsights.isEmpty()) {
          // Serve random insights.
          allInsights = service.getRandomInsights();
        }
        InsightResponse reply = InsightResponse.newBuilder().addAllInsights(allInsights).build();
        responseObserver.onNext(reply);
        responseObserver.onCompleted();
      } catch (StatusRuntimeException e) {
        logger.log(Level.WARN, "GetInsights Failed with status {}", e.getStatus());
        responseObserver.onError(e);
      }
    }
  }

  private static final ImmutableListMultimap<String, Insight> insightsMap = createInsightsMap();

  private Collection<Insight> getInsightsByCategory(String category) {
    return insightsMap.get(category);
  }

  private static final Random random = new Random();

  private List<Insight> getRandomInsights() {
    List<Insight> insights = new ArrayList<>(MAX_INSIGHTS_TO_SERVE);
    Collection<Insight> allInsights = insightsMap.values();
    for (int i = 0; i < MAX_INSIGHTS_TO_SERVE; i++) {
      insights.add(Iterables.get(allInsights, random.nextInt(allInsights.size())));
    }
    return insights;
  }

  private static InsightService getInstance() {
    return service;
  }

  /** Await termination on the main thread since the grpc library uses daemon threads. */
  private void blockUntilShutdown() throws InterruptedException {
    if (server != null) {
      server.awaitTermination();
    }
  }

  private static ImmutableListMultimap<String, Insight> createInsightsMap() {
    return ImmutableListMultimap.<String, Insight>builder()
        .put("equity", insight("CIGEQ", "Staying invested matters more than timing the market. See how we build global portfolios."))
        .put("emerging", insight("CIEMG", "Growth is shifting east and south. Explore emerging markets for the long term."))
        .put("income", insight("CIDIV", "Looking for income? Companies that raise dividends can help it keep pace with inflation."))
        .put("fixed-income", insight("CIGBL", "Bonds are back in balance. What higher yields mean for your portfolio."))
        .put("multi-asset", insight("CIBAL", "One fund, fully diversified, rebalanced for you."))
        .put("retirement", insight("CIT45", "Retiring around 2045? A plan that adjusts as you go."))
        .put("real-assets", insight("CIINF", "Essential services, long-term income: the case for infrastructure."))
        .put("sustainable", insight("CICLM", "The energy transition is a multi-decade investment theme."))
        .put("cash", insight("CIMMF", "Put waiting cash to work while you decide."))
        .put("index", insight("CIUSL", "Own 500 leading US companies for 0.04% a year."))
        .build();
  }

  private static Insight insight(String fundId, String text) {
    return Insight.newBuilder().setRedirectUrl("/fund/" + fundId).setText(text).build();
  }

  private static void initStats() {
    if (System.getenv("DISABLE_STATS") != null) {
      logger.info("Stats disabled.");
      return;
    }
    logger.info("Stats enabled, but temporarily unavailable");

    long sleepTime = 10; /* seconds */
    int maxAttempts = 5;

    // TODO(arbrown) Implement OpenTelemetry stats

  }

  private static void initTracing() {
    if (System.getenv("DISABLE_TRACING") != null) {
      logger.info("Tracing disabled.");
      return;
    }
    logger.info("Tracing enabled but temporarily unavailable");
    logger.info("See https://github.com/GoogleCloudPlatform/microservices-demo/issues/422 for more info.");

    // TODO(arbrown) Implement OpenTelemetry tracing
    
    logger.info("Tracing enabled - Stackdriver exporter initialized.");
  }

  /** Main launches the server from the command line. */
  public static void main(String[] args) throws IOException, InterruptedException {

    new Thread(
            () -> {
              initStats();
              initTracing();
            })
        .start();

    // Start the RPC server. You shouldn't see any output from gRPC before this.
    logger.info("InsightService starting.");
    final InsightService service = InsightService.getInstance();
    service.start();
    service.blockUntilShutdown();
  }
}
