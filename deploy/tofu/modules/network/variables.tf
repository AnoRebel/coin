variable "network_cidr" {
  description = "Address space for the private network."
  type        = string
}

variable "subnet_cidr" {
  description = "Subnet holding the validators and services."
  type        = string
}

variable "node_count" {
  description = "Number of validator hosts."
  type        = number
}
