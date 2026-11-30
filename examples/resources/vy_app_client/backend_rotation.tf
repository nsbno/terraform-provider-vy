resource "vy_app_client" "backend_application" {
  name = "infrademo-backend.vydev.io"
  type = "backend"

  scopes = [
    "https://infrademo.vydev.io/demo/read"
  ]

  auto_rotation = {
    enabled       = true
    schedule_days = 30
  }
}

# The application reads the secret from Secrets Manager, so it always gets the current one
data "aws_iam_policy_document" "read_client_secret" {
  statement {
    actions   = ["secretsmanager:GetSecretValue"]
    resources = [vy_app_client.backend_application.client_secret_arn]
  }

  statement {
    actions   = ["kms:Decrypt"]
    resources = ["*"]

    # The key is in the shared Cognito account, so the conditions limit it to this secret
    condition {
      test     = "StringEquals"
      variable = "kms:ViaService"
      values   = ["secretsmanager.eu-west-1.amazonaws.com"]
    }

    condition {
      test     = "StringEquals"
      variable = "kms:EncryptionContext:SecretARN"
      values   = [vy_app_client.backend_application.client_secret_arn]
    }
  }
}

# The role the application runs as
resource "aws_iam_role_policy" "read_client_secret" {
  role   = aws_iam_role.application.name
  policy = data.aws_iam_policy_document.read_client_secret.json
}
