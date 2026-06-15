# ZoikoNex GCP Deployment Guide

This guide outlines the recommended approach to deploy the full ZoikoNex project—consisting of 18 microservices and infrastructure dependencies (PostgreSQL, Redis, Kafka, Temporal)—onto Google Cloud Platform (GCP).

## Architecture Overview on GCP

To translate the local `docker-compose.yml` into a scalable cloud environment, the following GCP services are recommended:

- **Compute / Microservices (18 Services):** **Google Kubernetes Engine (GKE)**. GKE provides orchestration, auto-scaling, and self-healing for the Go/gRPC microservices.
- **Relational Database:** **Supabase**. A fully managed backend-as-a-service providing PostgreSQL.
- **Caching & KV Store:** **Memorystore for Redis**. A managed Redis 7 instance.
- **Event Streaming:** **GKE + Strimzi/Confluent Helm Charts** (or managed **Confluent Cloud**). Kafka, Zookeeper, and Schema Registry are best deployed via Helm to GKE or offloaded to a managed service.
- **Workflow Orchestration:** **GKE + Temporal Helm Charts** (or managed **Temporal Cloud**).
- **Container Registry:** **Google Artifact Registry (GAR)** to store and scan Docker images.
- **Networking:** **Cloud Load Balancing (Ingress)** to expose the HTTP and gRPC endpoints to the public internet securely.

---

## Prerequisites

1. **GCP Account** with billing enabled.
2. **Tools Installed Locally**:
   - `gcloud` CLI (authenticated via `gcloud auth login`)
   - `kubectl` (to interact with GKE)
   - `docker` (to build images)
   - `helm` (to deploy third-party charts like Kafka/Temporal)
3. **GCP Project** created and set as active:
   ```bash
   gcloud config set project YOUR_PROJECT_ID
   ```

---

## Step 1: Provision Managed Infrastructure

First, provision the managed data services to ensure they are ready before the microservices boot up.

### 1.1 Enable Required APIs
```bash
gcloud services enable compute.googleapis.com \
    container.googleapis.com \
    artifactregistry.googleapis.com \
    redis.googleapis.com
```

### 1.2 PostgreSQL Database (Supabase)
Since ZoikoNex uses **Supabase** for PostgreSQL, you do not need to provision Cloud SQL.
Simply ensure you have your Supabase Project connection string ready (e.g., `postgresql://postgres.[PROJECT-REF]:[PASSWORD]@aws-0-[REGION].pooler.supabase.com:6543/postgres`).

### 1.3 Memorystore for Redis (Redis 7)
Create a managed Redis instance.
```bash
gcloud redis instances create zoikonex-redis \
    --size=2 \
    --region=us-central1 \
    --redis-version=redis_7_0
```

### 1.4 Google Kubernetes Engine (GKE) Cluster
Create a GKE Autopilot or Standard cluster to host the microservices and infrastructure pods.
```bash
gcloud container clusters create-auto zoikonex-cluster \
    --region us-central1 \
    --project YOUR_PROJECT_ID

# Get cluster credentials
gcloud container clusters get-credentials zoikonex-cluster --region us-central1
```

---

## Step 2: Build and Push Docker Images

You have 18 microservices inside the `services/` directory. You need to build and push each to Google Artifact Registry.

### 2.1 Create an Artifact Registry Repository
```bash
gcloud artifacts repositories create zoikonex-repo \
    --repository-format=docker \
    --location=us-central1
```

### 2.2 Configure Docker Auth
```bash
gcloud auth configure-docker us-central1-docker.pkg.dev
```

### 2.3 Build and Push Script
You can write a simple bash script to iterate over your 18 services, build the image, and push it:

```bash
#!/bin/bash
PROJECT_ID="YOUR_PROJECT_ID"
REGION="us-central1"
REPO="zoikonex-repo"

# List of all 18 services
SERVICES=(
  "billing-invoice" "custmr-lfc-kyc" "customer-account"
  "dunning-collections-disputes" "evidence-ledger" "finance-fabric-ledger"
  "fraud-risk" "identity-tenancy" "integration-ecosystem"
  "order-management-provisioning" "partner-settlement" "payments"
  "product-catalogue-commercial" "rating-charging" "reporting-regulatory"
  "revenue-assurance" "tax-jurisdiction" "usage-ingestion-mediation"
)

for SERVICE in "${SERVICES[@]}"; do
  echo "Building and pushing $SERVICE..."
  IMAGE_URI="$REGION-docker.pkg.dev/$PROJECT_ID/$REPO/$SERVICE:latest"
  
  docker build -t $IMAGE_URI ./services/$SERVICE
  docker push $IMAGE_URI
done
```

---

## Step 3: Deploy Foundational Infrastructure to GKE

Services like Kafka, Zookeeper, and Temporal require specialized setups. Use Helm charts to deploy them into your GKE cluster.

### 3.1 Deploy Kafka & Zookeeper
Using the Strimzi Kafka Operator or Confluent Helm charts is recommended for Kubernetes.
```bash
helm repo add confluentinc https://confluentinc.github.io/cp-helm-charts/
helm repo update
helm install zoikonex-kafka confluentinc/cp-helm-charts --set cp-schema-registry.enabled=true
```

### 3.2 Deploy Temporal
Deploy Temporal using its official Helm chart, pointing it to your Supabase PostgreSQL instance.
```bash
helm repo add temporal https://go.temporal.io/helm-charts
helm repo update
# You will need to pass Supabase connection details via values.yaml
helm install zoikonex-temporal temporal/temporal --values temporal-values.yaml
```

---

## Step 4: Deploy the 18 Microservices

To transition from `docker-compose.yml` to Kubernetes, you need to create Kubernetes manifests (Deployment, Service, ConfigMap, Secret) for each of the 18 services.

### 4.1 Kubernetes Secrets & ConfigMaps
Store your database credentials and API keys in Kubernetes Secrets.
```yaml
# secret.yaml
apiVersion: v1
kind: Secret
metadata:
  name: zoikonex-secrets
type: Opaque
stringData:
  POSTGRES_DSN: "postgresql://postgres.[PROJECT-REF]:[PASSWORD]@aws-0-[REGION].pooler.supabase.com:6543/postgres?sslmode=disable"
  REDIS_PASSWORD: "YOUR_REDIS_PASSWORD"
```

### 4.2 Database Migrations (Init Job)
Instead of a `docker-compose` migration container, use a Kubernetes `Job` to run the migrations before the services start.
```yaml
# identity-migrate-job.yaml
apiVersion: batch/v1
kind: Job
metadata:
  name: identity-migrate
spec:
  template:
    spec:
      containers:
      - name: migrate
        image: migrate/migrate:v4.18.1
        command: ["-path=/migrations", "-database=$(POSTGRES_DSN)", "up"]
        volumeMounts:
        - name: migrations
          mountPath: /migrations
        envFrom:
        - secretRef:
            name: zoikonex-secrets
      volumes:
      - name: migrations
        configMap:
          name: identity-migrations-config # (or bake migrations into an image)
      restartPolicy: Never
```

### 4.3 Service Deployment Manifest (Example for `identity-tenancy`)
Create a manifest for each of the 18 services.
```yaml
# identity-tenancy-deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: identity-tenancy
spec:
  replicas: 2
  selector:
    matchLabels:
      app: identity-tenancy
  template:
    metadata:
      labels:
        app: identity-tenancy
    spec:
      containers:
      - name: identity-tenancy
        image: us-central1-docker.pkg.dev/YOUR_PROJECT_ID/zoikonex-repo/identity-tenancy:latest
        ports:
        - containerPort: 8080
        - containerPort: 50051
        envFrom:
        - secretRef:
            name: zoikonex-secrets
        env:
        - name: REDIS_ADDR
          value: "<MEMORYSTORE_IP>:6379"
---
apiVersion: v1
kind: Service
metadata:
  name: identity-tenancy
spec:
  selector:
    app: identity-tenancy
  ports:
  - name: http
    port: 8080
    targetPort: 8080
  - name: grpc
    port: 50051
    targetPort: 50051
```

Apply the manifests:
```bash
kubectl apply -f secret.yaml
kubectl apply -f identity-migrate-job.yaml
kubectl apply -f identity-tenancy-deployment.yaml
# Repeat for the remaining 17 services
```

---

## Step 5: External Ingress (API Gateway)

To expose your services to the internet, set up a GKE Ingress controller which provisions a GCP Cloud Load Balancer.

```yaml
# ingress.yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: zoikonex-ingress
  annotations:
    kubernetes.io/ingress.class: "gce"
spec:
  rules:
  - http:
      paths:
      - path: /identity/*
        pathType: Prefix
        backend:
          service:
            name: identity-tenancy
            port:
              number: 8080
      # Map additional routes for the other 17 services
```

Apply the ingress:
```bash
kubectl apply -f ingress.yaml
```

Once provisioned, GCP will assign a static external IP address to the Load Balancer, which you can map to your DNS records.

---

## Next Steps for Production

1. **Terraform**: Consider moving the `gcloud` commands from Step 1 into HashiCorp Terraform for Infrastructure-as-Code (IaC) governance.
2. **CI/CD Pipeline**: Setup **Cloud Build** or GitHub Actions to automate Step 2 and Step 4 whenever code is merged into the main branch.
3. **Monitoring**: GKE automatically integrates with GCP Cloud Monitoring (formerly Stackdriver). Add custom dashboards for your 18 services.
4. **Secrets Management**: Use **Google Secret Manager** instead of raw Kubernetes Secrets for enhanced security.
