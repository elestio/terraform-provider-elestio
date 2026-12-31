resource "elestio_marimo" "example" {
  project_id    = "2500"
  version       = "latest-sql"
  provider_name = "netcup"
  datacenter    = "nbg"
  server_type   = "MEDIUM-2C-4G"

}
