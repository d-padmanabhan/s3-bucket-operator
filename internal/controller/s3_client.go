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

	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// S3ClientFactory creates authenticated Amazon S3 clients for target accounts.
type S3ClientFactory interface {
	// ClientForTargetAccount returns a regional client using temporary target-role credentials.
	ClientForTargetAccount(
		ctx context.Context,
		targetAWSAccountID string,
		region string,
	) (*s3.Client, error)
}

// S3BucketAPI contains only the Amazon S3 operations used by the reconciler.
type S3BucketAPI interface {
	// HeadBucket determines whether a bucket exists and is accessible.
	HeadBucket(
		ctx context.Context,
		input *s3.HeadBucketInput,
		options ...func(*s3.Options),
	) (*s3.HeadBucketOutput, error)
	// CreateBucket creates a bucket.
	CreateBucket(
		ctx context.Context,
		input *s3.CreateBucketInput,
		options ...func(*s3.Options),
	) (*s3.CreateBucketOutput, error)
	// GetBucketVersioning reads a bucket's versioning state.
	GetBucketVersioning(
		ctx context.Context,
		input *s3.GetBucketVersioningInput,
		options ...func(*s3.Options),
	) (*s3.GetBucketVersioningOutput, error)
	// PutBucketVersioning changes a bucket's versioning state.
	PutBucketVersioning(
		ctx context.Context,
		input *s3.PutBucketVersioningInput,
		options ...func(*s3.Options),
	) (*s3.PutBucketVersioningOutput, error)
	// PutBucketTagging replaces a bucket's tags.
	PutBucketTagging(
		ctx context.Context,
		input *s3.PutBucketTaggingInput,
		options ...func(*s3.Options),
	) (*s3.PutBucketTaggingOutput, error)
	// DeleteBucketTagging removes all tags from a bucket.
	DeleteBucketTagging(
		ctx context.Context,
		input *s3.DeleteBucketTaggingInput,
		options ...func(*s3.Options),
	) (*s3.DeleteBucketTaggingOutput, error)
	// DeleteBucket deletes an empty bucket.
	DeleteBucket(
		ctx context.Context,
		input *s3.DeleteBucketInput,
		options ...func(*s3.Options),
	) (*s3.DeleteBucketOutput, error)
	// ListObjectVersions lists object versions and delete markers.
	ListObjectVersions(
		ctx context.Context,
		input *s3.ListObjectVersionsInput,
		options ...func(*s3.Options),
	) (*s3.ListObjectVersionsOutput, error)
	// DeleteObjects deletes object versions and delete markers.
	DeleteObjects(
		ctx context.Context,
		input *s3.DeleteObjectsInput,
		options ...func(*s3.Options),
	) (*s3.DeleteObjectsOutput, error)
}
