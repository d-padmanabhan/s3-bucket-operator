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

package awsclient

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	ststypes "github.com/aws/aws-sdk-go-v2/service/sts/types"
	"github.com/aws/smithy-go"
)

type fakeAssumeRoleClient struct {
	mu       sync.Mutex
	inputs   []*sts.AssumeRoleInput
	response *sts.AssumeRoleOutput
	err      error
}

func (client *fakeAssumeRoleClient) AssumeRole(
	ctx context.Context,
	input *sts.AssumeRoleInput,
	_ ...func(*sts.Options),
) (*sts.AssumeRoleOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	client.mu.Lock()
	defer client.mu.Unlock()
	client.inputs = append(client.inputs, input)
	return client.response, client.err
}

func (client *fakeAssumeRoleClient) callCount() int {
	client.mu.Lock()
	defer client.mu.Unlock()
	return len(client.inputs)
}

func (client *fakeAssumeRoleClient) firstInput() *sts.AssumeRoleInput {
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.inputs) == 0 {
		return nil
	}
	return client.inputs[0]
}

func successfulAssumeRoleResponse() *sts.AssumeRoleOutput {
	return &sts.AssumeRoleOutput{
		Credentials: &ststypes.Credentials{
			AccessKeyId:     aws.String("test-access-key"),
			SecretAccessKey: aws.String("test-secret-key"),
			SessionToken:    aws.String("test-session-token"),
			Expiration:      aws.Time(time.Now().Add(time.Hour)),
		},
	}
}

func TestNewCrossAccountS3ClientFactoryValidatesAllowedAccounts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		accountIDs []string
		wantError  bool
	}{
		{name: "accepts empty deny-all list", accountIDs: nil, wantError: false},
		{name: "accepts valid account", accountIDs: []string{"111122223333"}, wantError: false},
		{name: "ignores empty entries", accountIDs: []string{"", "  ", "111122223333"}, wantError: false},
		{name: "deduplicates accounts", accountIDs: []string{"111122223333", "111122223333"}, wantError: false},
		{name: "rejects short account", accountIDs: []string{"1234"}, wantError: true},
		{name: "rejects non-digit account", accountIDs: []string{"11112222abcd"}, wantError: true},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := newCrossAccountS3ClientFactory(
				aws.Config{},
				&fakeAssumeRoleClient{response: successfulAssumeRoleResponse()},
				testCase.accountIDs,
			)
			if testCase.wantError && err == nil {
				t.Fatal("expected an error")
			}
			if !testCase.wantError && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestClientForTargetAccountAssumesFixedRoleAndReusesCredentials(t *testing.T) {
	t.Parallel()

	assumeRoleClient := &fakeAssumeRoleClient{response: successfulAssumeRoleResponse()}
	factory, err := newCrossAccountS3ClientFactory(
		aws.Config{},
		assumeRoleClient,
		[]string{"111122223333"},
	)
	if err != nil {
		t.Fatalf("create factory: %v", err)
	}

	for range 2 {
		client, clientErr := factory.ClientForTargetAccount(
			context.Background(),
			"111122223333",
			"us-east-1",
		)
		if clientErr != nil {
			t.Fatalf("create S3 client: %v", clientErr)
		}
		if client.Options().Region != "us-east-1" {
			t.Fatalf("region = %q, want %q", client.Options().Region, "us-east-1")
		}
	}

	if assumeRoleClient.callCount() != 1 {
		t.Fatalf("AssumeRole calls = %d, want 1", assumeRoleClient.callCount())
	}
	input := assumeRoleClient.firstInput()
	if got := aws.ToString(input.RoleArn); got != "arn:aws:iam::111122223333:role/tfc-automation-role" {
		t.Fatalf("role ARN = %q", got)
	}
	if got := aws.ToString(input.RoleSessionName); got != "s3-bucket-operator" {
		t.Fatalf("role session name = %q", got)
	}
}

func TestClientForTargetAccountDeniesUnlistedAccountBeforeSTS(t *testing.T) {
	t.Parallel()

	assumeRoleClient := &fakeAssumeRoleClient{response: successfulAssumeRoleResponse()}
	factory, err := newCrossAccountS3ClientFactory(
		aws.Config{},
		assumeRoleClient,
		[]string{"111122223333"},
	)
	if err != nil {
		t.Fatalf("create factory: %v", err)
	}

	_, err = factory.ClientForTargetAccount(context.Background(), "444455556666", "us-east-1")
	if !errors.Is(err, ErrTargetAWSAccountNotAllowed) {
		t.Fatalf("error = %v, want ErrTargetAWSAccountNotAllowed", err)
	}
	if assumeRoleClient.callCount() != 0 {
		t.Fatalf("AssumeRole calls = %d, want 0", assumeRoleClient.callCount())
	}
}

func TestClientForTargetAccountPreservesAssumeRoleFailure(t *testing.T) {
	t.Parallel()

	accessDenied := &smithy.GenericAPIError{
		Code:    "AccessDenied",
		Message: "not authorized to assume target role",
	}
	factory, err := newCrossAccountS3ClientFactory(
		aws.Config{},
		&fakeAssumeRoleClient{err: accessDenied},
		[]string{"111122223333"},
	)
	if err != nil {
		t.Fatalf("create factory: %v", err)
	}

	_, err = factory.ClientForTargetAccount(context.Background(), "111122223333", "us-east-1")
	if err == nil {
		t.Fatal("expected an error")
	}
	var apiError smithy.APIError
	if !errors.As(err, &apiError) || apiError.ErrorCode() != "AccessDenied" {
		t.Fatalf("error = %v, want preserved AccessDenied", err)
	}
}

func TestClientForTargetAccountHonorsCancellation(t *testing.T) {
	t.Parallel()

	factory, err := newCrossAccountS3ClientFactory(
		aws.Config{},
		&fakeAssumeRoleClient{response: successfulAssumeRoleResponse()},
		[]string{"111122223333"},
	)
	if err != nil {
		t.Fatalf("create factory: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = factory.ClientForTargetAccount(ctx, "111122223333", "us-east-1")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}
