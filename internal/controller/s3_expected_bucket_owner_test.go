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

package controller

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const testExpectedBucketOwnerID = "111122223333"

type recordingS3BucketAPI struct {
	headInputs                 []*s3.HeadBucketInput
	getVersioningInput         *s3.GetBucketVersioningInput
	putVersioningInput         *s3.PutBucketVersioningInput
	putTaggingInput            *s3.PutBucketTaggingInput
	deleteTaggingInput         *s3.DeleteBucketTaggingInput
	deleteBucketInput          *s3.DeleteBucketInput
	listObjectVersionsInput    *s3.ListObjectVersionsInput
	deleteObjectsInput         *s3.DeleteObjectsInput
	listObjectVersionsResponse *s3.ListObjectVersionsOutput
}

func (client *recordingS3BucketAPI) HeadBucket(
	_ context.Context,
	input *s3.HeadBucketInput,
	_ ...func(*s3.Options),
) (*s3.HeadBucketOutput, error) {
	client.headInputs = append(client.headInputs, input)
	return &s3.HeadBucketOutput{}, nil
}

func (*recordingS3BucketAPI) CreateBucket(
	_ context.Context,
	_ *s3.CreateBucketInput,
	_ ...func(*s3.Options),
) (*s3.CreateBucketOutput, error) {
	return &s3.CreateBucketOutput{}, nil
}

func (client *recordingS3BucketAPI) GetBucketVersioning(
	_ context.Context,
	input *s3.GetBucketVersioningInput,
	_ ...func(*s3.Options),
) (*s3.GetBucketVersioningOutput, error) {
	client.getVersioningInput = input
	return &s3.GetBucketVersioningOutput{Status: s3types.BucketVersioningStatusSuspended}, nil
}

func (client *recordingS3BucketAPI) PutBucketVersioning(
	_ context.Context,
	input *s3.PutBucketVersioningInput,
	_ ...func(*s3.Options),
) (*s3.PutBucketVersioningOutput, error) {
	client.putVersioningInput = input
	return &s3.PutBucketVersioningOutput{}, nil
}

func (client *recordingS3BucketAPI) PutBucketTagging(
	_ context.Context,
	input *s3.PutBucketTaggingInput,
	_ ...func(*s3.Options),
) (*s3.PutBucketTaggingOutput, error) {
	client.putTaggingInput = input
	return &s3.PutBucketTaggingOutput{}, nil
}

func (client *recordingS3BucketAPI) DeleteBucketTagging(
	_ context.Context,
	input *s3.DeleteBucketTaggingInput,
	_ ...func(*s3.Options),
) (*s3.DeleteBucketTaggingOutput, error) {
	client.deleteTaggingInput = input
	return &s3.DeleteBucketTaggingOutput{}, nil
}

func (client *recordingS3BucketAPI) DeleteBucket(
	_ context.Context,
	input *s3.DeleteBucketInput,
	_ ...func(*s3.Options),
) (*s3.DeleteBucketOutput, error) {
	client.deleteBucketInput = input
	return &s3.DeleteBucketOutput{}, nil
}

func (client *recordingS3BucketAPI) ListObjectVersions(
	_ context.Context,
	input *s3.ListObjectVersionsInput,
	_ ...func(*s3.Options),
) (*s3.ListObjectVersionsOutput, error) {
	client.listObjectVersionsInput = input
	return client.listObjectVersionsResponse, nil
}

func (client *recordingS3BucketAPI) DeleteObjects(
	_ context.Context,
	input *s3.DeleteObjectsInput,
	_ ...func(*s3.Options),
) (*s3.DeleteObjectsOutput, error) {
	client.deleteObjectsInput = input
	return &s3.DeleteObjectsOutput{}, nil
}

func TestS3OperationsRequireExpectedBucketOwner(t *testing.T) {
	t.Parallel()

	const (
		bucketName = "acme-owner-boundary-123456"
	)
	client := &recordingS3BucketAPI{
		listObjectVersionsResponse: &s3.ListObjectVersionsOutput{
			Versions: []s3types.ObjectVersion{
				{Key: aws.String("object"), VersionId: aws.String("version")},
			},
		},
	}
	ctx := context.Background()

	if _, err := ensureBucketExists(ctx, client, bucketName, "us-east-1", testExpectedBucketOwnerID); err != nil {
		t.Fatalf("ensure bucket exists: %v", err)
	}
	if err := reconcileBucketVersioning(ctx, client, bucketName, testExpectedBucketOwnerID, true); err != nil {
		t.Fatalf("reconcile bucket versioning: %v", err)
	}
	if err := reconcileBucketTags(ctx, client, bucketName, testExpectedBucketOwnerID, nil); err != nil {
		t.Fatalf("delete bucket tags: %v", err)
	}
	if err := reconcileBucketTags(
		ctx,
		client,
		bucketName,
		testExpectedBucketOwnerID,
		map[string]string{"environment": "test"},
	); err != nil {
		t.Fatalf("reconcile bucket tags: %v", err)
	}
	if err := deleteBucketIfExists(ctx, client, bucketName, testExpectedBucketOwnerID, true); err != nil {
		t.Fatalf("delete bucket: %v", err)
	}

	for index, input := range client.headInputs {
		assertExpectedBucketOwner(t, "HeadBucket", index, input.ExpectedBucketOwner)
	}
	assertExpectedBucketOwner(t, "GetBucketVersioning", 0, client.getVersioningInput.ExpectedBucketOwner)
	assertExpectedBucketOwner(t, "PutBucketVersioning", 0, client.putVersioningInput.ExpectedBucketOwner)
	assertExpectedBucketOwner(t, "DeleteBucketTagging", 0, client.deleteTaggingInput.ExpectedBucketOwner)
	assertExpectedBucketOwner(t, "PutBucketTagging", 0, client.putTaggingInput.ExpectedBucketOwner)
	assertExpectedBucketOwner(t, "DeleteBucket", 0, client.deleteBucketInput.ExpectedBucketOwner)
	assertExpectedBucketOwner(t, "ListObjectVersions", 0, client.listObjectVersionsInput.ExpectedBucketOwner)
	assertExpectedBucketOwner(t, "DeleteObjects", 0, client.deleteObjectsInput.ExpectedBucketOwner)
}

func assertExpectedBucketOwner(
	t *testing.T,
	operation string,
	index int,
	actual *string,
) {
	t.Helper()
	if aws.ToString(actual) != testExpectedBucketOwnerID {
		t.Fatalf(
			"%s input %d expected owner = %q, want %q",
			operation,
			index,
			aws.ToString(actual),
			testExpectedBucketOwnerID,
		)
	}
}
