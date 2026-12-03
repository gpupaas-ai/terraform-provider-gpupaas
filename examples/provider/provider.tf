terraform {
  required_version = ">= 1.5.0"

  required_providers {
    gpupaas = {
      source  = "gpupaas-ai/gpupaas"
      version = "~> 0.1"
    }
  }
}

# All attributes are optional; explicit values override the corresponding
# environment variables (GPUPAAS_ENDPOINT, GPUPAAS_API_KEY, GPUPAAS_ORGANIZATION_ID, GPUPAAS_REQUEST_TIMEOUT, GPUPAAS_INSECURE). Endpoint defaults to
# https://console.gpupaas.ai. api_key is the API key you copy from the console.
provider "gpupaas" {
  endpoint = "https://console.gpupaas.ai"
  api_key  = var.gpupaas_api_key

  # Optional. The organization the key acts in: its id or its exact, case-sensitive name. Leave it out with an
  # organization-level API key; a partner-level key must set it (GPUPAAS_ORGANIZATION_ID).
  # organization_id = "my-organization"

  # Optional. Time limit for one API request (default 30s). Raise it for very large clusters (GPUPAAS_REQUEST_TIMEOUT).
  # request_timeout = "90s"

  # Optional. Skip TLS verification: test environments with self-signed certificates only (GPUPAAS_INSECURE).
  # insecure = true
}

variable "gpupaas_api_key" {
  type      = string
  sensitive = true
}
