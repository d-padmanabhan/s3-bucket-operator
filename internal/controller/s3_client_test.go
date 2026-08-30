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
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	awsv1alpha1 "github.com/d-padmanabhan/s3-bucket-operator/api/v1alpha1"
	"github.com/d-padmanabhan/s3-bucket-operator/internal/awsclient"
)

type recordingS3ClientFactory struct {
	targetAWSAccountID string
	region             string
	client             *s3.Client
	err                error
}

func (factory *recordingS3ClientFactory) ClientForTargetAccount(
	_ context.Context,
	targetAWSAccountID string,
	region string,
) (*s3.Client, error) {
	factory.targetAWSAccountID = targetAWSAccountID
	factory.region = region
	return factory.client, factory.err
}

func TestS3ClientForBucketPassesTargetAccountAndFailsClosed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		deleting      bool
		initialPhase  string
		expectedPhase string
	}{
		{
			name:          "active bucket is marked failed",
			deleting:      false,
			expectedPhase: "Failed",
		},
		{
			name:          "deleting bucket remains deleting",
			deleting:      true,
			initialPhase:  "Deleting",
			expectedPhase: "Deleting",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			scheme := runtime.NewScheme()
			if err := awsv1alpha1.AddToScheme(scheme); err != nil {
				t.Fatalf("add S3Bucket API to scheme: %v", err)
			}

			bucket := &awsv1alpha1.S3Bucket{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-bucket",
					Namespace: "default",
				},
				Spec: awsv1alpha1.S3BucketSpec{
					BucketName:         "acme-test-bucket-123456",
					Region:             "us-east-1",
					TargetAWSAccountID: "444455556666",
				},
				Status: awsv1alpha1.S3BucketStatus{Phase: testCase.initialPhase},
			}
			kubernetesClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithStatusSubresource(&awsv1alpha1.S3Bucket{}).
				WithObjects(bucket).
				Build()
			factory := &recordingS3ClientFactory{
				err: fmt.Errorf(
					"test denial: %w",
					awsclient.ErrTargetAWSAccountNotAllowed,
				),
			}
			reconciler := &S3BucketReconciler{
				Client:          kubernetesClient,
				Scheme:          scheme,
				S3ClientFactory: factory,
			}

			s3Client, result, err := reconciler.s3ClientForBucket(
				context.Background(),
				bucket,
				testCase.deleting,
			)
			if err != nil {
				t.Fatalf("get S3 client: %v", err)
			}
			if s3Client != nil {
				t.Fatal("expected no S3 client")
			}
			if result.RequeueAfter != 0 {
				t.Fatalf("requeue after = %v, want zero", result.RequeueAfter)
			}
			if factory.targetAWSAccountID != "444455556666" {
				t.Fatalf("target account = %q", factory.targetAWSAccountID)
			}
			if factory.region != "us-east-1" {
				t.Fatalf("region = %q", factory.region)
			}

			updated := &awsv1alpha1.S3Bucket{}
			key := types.NamespacedName{Name: bucket.Name, Namespace: bucket.Namespace}
			if err := kubernetesClient.Get(context.Background(), key, updated); err != nil {
				t.Fatalf("get updated bucket: %v", err)
			}
			if updated.Status.Phase != testCase.expectedPhase {
				t.Fatalf("phase = %q, want %q", updated.Status.Phase, testCase.expectedPhase)
			}
			if len(updated.Status.Conditions) != 1 {
				t.Fatalf("conditions = %d, want 1", len(updated.Status.Conditions))
			}
			if updated.Status.Conditions[0].Reason != "TargetAccountNotAllowed" {
				t.Fatalf("condition reason = %q", updated.Status.Conditions[0].Reason)
			}
		})
	}
}

func TestReconcileDoesNotAddFinalizerForDisallowedTargetAccount(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	if err := awsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add S3Bucket API to scheme: %v", err)
	}

	bucket := &awsv1alpha1.S3Bucket{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "disallowed-target-account",
			Namespace: "default",
		},
		Spec: awsv1alpha1.S3BucketSpec{
			BucketName:         "acme-disallowed-account-123456",
			Region:             "us-east-1",
			TargetAWSAccountID: "444455556666",
		},
	}
	kubernetesClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&awsv1alpha1.S3Bucket{}).
		WithObjects(bucket).
		Build()
	reconciler := &S3BucketReconciler{
		Client: kubernetesClient,
		Scheme: scheme,
		S3ClientFactory: &recordingS3ClientFactory{
			err: fmt.Errorf("test denial: %w", awsclient.ErrTargetAWSAccountNotAllowed),
		},
	}

	_, err := reconciler.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: bucket.Name, Namespace: bucket.Namespace},
	})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	updated := &awsv1alpha1.S3Bucket{}
	if err := kubernetesClient.Get(
		context.Background(),
		types.NamespacedName{Name: bucket.Name, Namespace: bucket.Namespace},
		updated,
	); err != nil {
		t.Fatalf("get updated bucket: %v", err)
	}
	if len(updated.Finalizers) != 0 {
		t.Fatalf("finalizers = %#v, want none", updated.Finalizers)
	}
	if updated.Status.Phase != "Failed" {
		t.Fatalf("phase = %q, want Failed", updated.Status.Phase)
	}
}
