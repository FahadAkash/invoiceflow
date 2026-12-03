terraform {
  required_version = ">= 1.7.0"
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 6.0"
    }
  }
}

provider "google" {
  project = var.project_id
  region  = var.region
}

resource "google_artifact_registry_repository" "invoiceflow" {
  location      = var.region
  repository_id = "invoiceflow"
  format        = "DOCKER"
}

resource "google_sql_database_instance" "postgres" {
  name             = "invoiceflow-pg"
  database_version = "POSTGRES_16"
  region           = var.region
  settings {
    tier = var.db_tier
    backup_configuration {
      enabled                        = true
      point_in_time_recovery_enabled = true
    }
  }
}

resource "google_redis_instance" "asynq" {
  name           = "invoiceflow-redis"
  tier           = "STANDARD_HA"
  memory_size_gb = 2
  region         = var.region
}

resource "google_storage_bucket" "documents" {
  name                        = "${var.project_id}-invoiceflow-docs"
  location                    = var.region
  uniform_bucket_level_access = true
}

resource "google_bigquery_dataset" "analytics" {
  dataset_id = "invoiceflow_analytics"
  location   = var.region
}

resource "google_secret_manager_secret" "lhdn_credentials" {
  secret_id = "invoiceflow-lhdn-credentials"
  replication {
    auto {}
  }
}

resource "google_cloud_run_v2_service" "api" {
  name     = "invoiceflow-api"
  location = var.region
  template {
    containers {
      image = "${var.region}-docker.pkg.dev/${var.project_id}/invoiceflow/api:latest"
    }
  }
}
