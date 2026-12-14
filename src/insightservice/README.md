# Insight Service

The Insight service provides advertisement based on context keys. If no context keys are provided then it returns random ads.

## Building locally

The Insight service uses gradlew to compile/install/distribute. Gradle wrapper is already part of the source code. To build Insight Service, run:

```
./gradlew installDist
```
It will create executable script src/insightservice/build/install/cymbalinvestments/bin/InsightService

### Upgrading gradle version
If you need to upgrade the version of gradle then run

```
./gradlew wrapper --gradle-version <new-version>
```

## Building docker image

From `src/insightservice/`, run:

```
docker build ./
```

