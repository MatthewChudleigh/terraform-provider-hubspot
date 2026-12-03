terraform {
  required_providers {
    hubspot = {
      source  = "matthewchudleigh/hubspot"
      version = "~> 0.1"
    }
  }
}

# The provider reads the token from HUBSPOT_ACCESS_TOKEN when access_token is
# not set. Give the token the CRM schema scopes that your resources need.
provider "hubspot" {
  # access_token   = var.hubspot_access_token
  destroy_behavior = "archive" # or "error"
}
