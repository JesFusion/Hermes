# Terraform cannot create its own backend: the S3 bucket and DynamoDB lock table must
# exist before `terraform init`, and the bucket name below is a placeholder that must
# be replaced with one that's globally unique.
terraform {
  backend "s3" {
    bucket         = "REPLACE_WITH_YOUR_UNIQUE_BUCKET_NAME"
    key            = "hermes-dispatch/terraform.tfstate"
    region         = "us-east-1"
    dynamodb_table = "hermes-dispatch-tf-lock"
    encrypt        = true
  }
}
