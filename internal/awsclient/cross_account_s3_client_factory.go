/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package awsclient constructs authenticated AWS service clients for the operator.
package awsclient

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

const targetRoleName = "tfc-automation-role"

// ErrTargetAWSAccountNotAllowed indicates that an account is not in the controller's allowlist.
var ErrTargetAWSAccountNotAllowed = errors.New("target AWS account is not allowed")

// CrossAccountS3ClientFactory creates Amazon S3 clients authenticated as a
// fixed role in an allowlisted target account. It is safe for concurrent use.
type CrossAccountS3ClientFactory struct {
	baseConfig           aws.Config
	credentialsByAccount map[string]aws.CredentialsProvider
}

// NewCrossAccountS3ClientFactory creates a factory backed by one shared STS
// client. The allowed account list is copied and cannot be changed afterward.
func NewCrossAccountS3ClientFactory(
	baseConfig aws.Config,
	allowedTargetAWSAccountIDs []string,
) (*CrossAccountS3ClientFactory, error) {
	return newCrossAccountS3ClientFactory(
		baseConfig,
		sts.NewFromConfig(baseConfig),
		allowedTargetAWSAccountIDs,
	)
}

func newCrossAccountS3ClientFactory(
	baseConfig aws.Config,
	assumeRoleClient stscreds.AssumeRoleAPIClient,
	allowedTargetAWSAccountIDs []string,
) (*CrossAccountS3ClientFactory, error) {
	if assumeRoleClient == nil {
		return nil, errors.New("assume role client is required")
	}

	credentialsByAccount := make(map[string]aws.CredentialsProvider, len(allowedTargetAWSAccountIDs))
	for _, accountID := range allowedTargetAWSAccountIDs {
		accountID = strings.TrimSpace(accountID)
		if accountID == "" {
			continue
		}
		if err := validateAWSAccountID(accountID); err != nil {
			return nil, fmt.Errorf("validate allowed target AWS account ID: %w", err)
		}
		if _, exists := credentialsByAccount[accountID]; exists {
			continue
		}

		provider := stscreds.NewAssumeRoleProvider(
			assumeRoleClient,
			targetRoleARN(accountID),
			func(options *stscreds.AssumeRoleOptions) {
				options.RoleSessionName = "s3-bucket-operator"
			},
		)
		credentialsByAccount[accountID] = aws.NewCredentialsCache(provider)
	}

	return &CrossAccountS3ClientFactory{
		baseConfig:           baseConfig,
		credentialsByAccount: credentialsByAccount,
	}, nil
}

// ClientForTargetAccount returns an Amazon S3 client that uses temporary
// credentials for the target account. It retrieves credentials before returning
// so role-assumption failures are reported at the client-creation boundary.
func (factory *CrossAccountS3ClientFactory) ClientForTargetAccount(
	ctx context.Context,
	targetAWSAccountID string,
	region string,
) (*s3.Client, error) {
	if factory == nil {
		return nil, errors.New("cross-account S3 client factory is required")
	}
	if err := validateAWSAccountID(targetAWSAccountID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(region) == "" {
		return nil, errors.New("AWS Region is required")
	}

	credentialsProvider, allowed := factory.credentialsByAccount[targetAWSAccountID]
	if !allowed {
		return nil, fmt.Errorf("%w: %s", ErrTargetAWSAccountNotAllowed, targetAWSAccountID)
	}
	if _, err := credentialsProvider.Retrieve(ctx); err != nil {
		return nil, fmt.Errorf("assume %s in target AWS account: %w", targetRoleName, err)
	}

	targetConfig := factory.baseConfig.Copy()
	targetConfig.Region = region
	targetConfig.Credentials = credentialsProvider

	return s3.NewFromConfig(targetConfig), nil
}

func validateAWSAccountID(accountID string) error {
	if len(accountID) != 12 {
		return fmt.Errorf("AWS account ID must contain exactly 12 digits")
	}
	for _, character := range accountID {
		if character < '0' || character > '9' {
			return fmt.Errorf("AWS account ID must contain only digits")
		}
	}
	return nil
}

func targetRoleARN(accountID string) string {
	return fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, targetRoleName)
}
