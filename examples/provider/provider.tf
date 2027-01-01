terraform {
  required_providers {
    elestio = {
      source = "elestio/elestio"
    }
  }
}

# Configure the provider
provider "elestio" {
  email     = "<elestio_email>"
  api_token = "<elestio_api_token>"
}

# Read a project created in the dashboard
data "elestio_project" "project" {
  id = "2500" # ID of a project created in the dashboard
}

# Create a postgresql service
resource "elestio_postgresql" "database" {
  project_id    = data.elestio_project.project.id
  provider_name = "netcup"
  datacenter    = "nbg"
  server_type   = "MEDIUM-2C-4G"
}
