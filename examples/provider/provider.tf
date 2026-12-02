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
# environment variables (GPUPAAS_ENDPOINT, GPUPAAS_API_KEY). Endpoint defaults to
# https://console.gpupaas.ai. api_key is the API key you copy from the console.
provider "gpupaas" {
  endpoint = "https://console.gpupaas.ai"
  api_key  = var.gpupaas_api_key
}

variable "gpupaas_api_key" {
  type      = string
  sensitive = true
}
