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
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	awsv1alpha1 "github.com/d-padmanabhan/s3-bucket-operator/api/v1alpha1"
	"github.com/d-padmanabhan/s3-bucket-operator/internal/awsclient"
)

// S3BucketReconciler reconciles S3Bucket resources with Amazon S3.
type S3BucketReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// S3ClientFactory supplies clients authenticated to allowlisted target accounts.
	S3ClientFactory S3ClientFactory
}

// +kubebuilder:rbac:groups=aws.techfueled.dev,resources=s3buckets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=aws.techfueled.dev,resources=s3buckets/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=aws.techfueled.dev,resources=s3buckets/finalizers,verbs=update

// Reconcile moves the target account's Amazon S3 bucket toward the desired state.
//
// For more details, check Reconcile and its Result here:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.22.4/pkg/reconcile
func (r *S3BucketReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	bucket := &awsv1alpha1.S3Bucket{}
	if err := r.Get(ctx, req.NamespacedName, bucket); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	if bucket.DeletionTimestamp != nil {
		return r.reconcileBucketDeletion(ctx, bucket)
	}

	return r.reconcileBucketDesiredState(ctx, bucket)
}

const (
	s3BucketFinalizer   = "aws.techfueled.dev/s3bucket-finalizer"
	awsOperationTimeout = 2 * time.Minute
)

func (r *S3BucketReconciler) reconcileBucketDeletion(
	ctx context.Context,
	bucket *awsv1alpha1.S3Bucket,
) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	if bucket.Status.Phase != "Deleting" {
		bucket.Status.Phase = "Deleting"
		bucket.Status.ObservedGeneration = bucket.Generation
		setBucketStatusCondition(&bucket.Status.Conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionFalse,
			Reason:             "Deleting",
			Message:            "Deletion in progress",
			ObservedGeneration: bucket.Generation,
		})
		if err := r.Status().Update(ctx, bucket); err != nil {
			return ctrl.Result{}, fmt.Errorf("update deleting status: %w", err)
		}
	}

	if !controllerutil.ContainsFinalizer(bucket, s3BucketFinalizer) {
		return ctrl.Result{}, nil
	}

	s3Client, result, err := r.s3ClientForBucket(ctx, bucket, true)
	if err != nil {
		return result, err
	}
	if s3Client == nil {
		return result, nil
	}

	awsCtx, cancel := context.WithTimeout(ctx, awsOperationTimeout)
	defer cancel()

	if err := deleteBucketIfExists(
		awsCtx,
		s3Client,
		bucket.Spec.BucketName,
		bucket.Spec.TargetAWSAccountID,
		bucket.Spec.ForceDelete,
	); err != nil {
		log.Error(err, "failed to delete bucket",
			"bucketName", bucket.Spec.BucketName,
			"targetAWSAccountID", bucket.Spec.TargetAWSAccountID,
		)
		setBucketStatusCondition(&bucket.Status.Conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionFalse,
			Reason:             "DeleteFailed",
			Message:            "Unable to delete the target Amazon S3 bucket",
			ObservedGeneration: bucket.Generation,
		})
		if statusErr := r.Status().Update(ctx, bucket); statusErr != nil {
			return ctrl.Result{}, fmt.Errorf("update bucket deletion failure status: %w", statusErr)
		}
		return ctrl.Result{RequeueAfter: 15 * time.Second}, nil
	}

	controllerutil.RemoveFinalizer(bucket, s3BucketFinalizer)
	if err := r.Update(ctx, bucket); err != nil {
		return ctrl.Result{}, fmt.Errorf("remove S3Bucket finalizer: %w", err)
	}
	return ctrl.Result{}, nil
}

func (r *S3BucketReconciler) reconcileBucketDesiredState(
	ctx context.Context,
	bucket *awsv1alpha1.S3Bucket,
) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	s3Client, result, err := r.s3ClientForBucket(ctx, bucket, false)
	if err != nil {
		return result, err
	}
	if s3Client == nil {
		return result, nil
	}

	if !controllerutil.ContainsFinalizer(bucket, s3BucketFinalizer) {
		controllerutil.AddFinalizer(bucket, s3BucketFinalizer)
		if err := r.Update(ctx, bucket); err != nil {
			return ctrl.Result{}, fmt.Errorf("add S3Bucket finalizer: %w", err)
		}
		return ctrl.Result{}, nil
	}

	awsCtx, cancel := context.WithTimeout(ctx, awsOperationTimeout)
	defer cancel()

	created, err := ensureBucketExists(
		awsCtx,
		s3Client,
		bucket.Spec.BucketName,
		bucket.Spec.Region,
		bucket.Spec.TargetAWSAccountID,
	)
	if err != nil {
		log.Error(err, "failed to ensure bucket exists",
			"bucketName", bucket.Spec.BucketName,
			"targetAWSAccountID", bucket.Spec.TargetAWSAccountID,
		)
		return r.recordBucketFailure(
			ctx,
			bucket,
			"CreateOrCheckFailed",
			"Unable to create or inspect the target Amazon S3 bucket",
			30*time.Second,
		)
	}

	if created {
		bucket.Status.Phase = "Creating"
		bucket.Status.ObservedGeneration = bucket.Generation
		setBucketStatusCondition(&bucket.Status.Conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionFalse,
			Reason:             "Creating",
			Message:            "Bucket creation requested",
			ObservedGeneration: bucket.Generation,
		})
		bucket.Status.BucketARN = fmt.Sprintf("arn:aws:s3:::%s", bucket.Spec.BucketName)
		if err := r.Status().Update(ctx, bucket); err != nil {
			return ctrl.Result{}, fmt.Errorf("update bucket creating status: %w", err)
		}
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}

	if err := reconcileBucketVersioning(
		awsCtx,
		s3Client,
		bucket.Spec.BucketName,
		bucket.Spec.TargetAWSAccountID,
		bucket.Spec.Versioning,
	); err != nil {
		log.Error(err, "failed to reconcile bucket versioning",
			"bucketName", bucket.Spec.BucketName,
			"targetAWSAccountID", bucket.Spec.TargetAWSAccountID,
		)
		return r.recordBucketFailure(
			ctx,
			bucket,
			"VersioningSyncFailed",
			"Unable to reconcile Amazon S3 bucket versioning",
			30*time.Second,
		)
	}

	if err := reconcileBucketTags(
		awsCtx,
		s3Client,
		bucket.Spec.BucketName,
		bucket.Spec.TargetAWSAccountID,
		bucket.Spec.Tags,
	); err != nil {
		log.Error(err, "failed to reconcile bucket tags",
			"bucketName", bucket.Spec.BucketName,
			"targetAWSAccountID", bucket.Spec.TargetAWSAccountID,
		)
		return r.recordBucketFailure(
			ctx,
			bucket,
			"TagsSyncFailed",
			"Unable to reconcile Amazon S3 bucket tags",
			30*time.Second,
		)
	}

	bucket.Status.Phase = "Ready"
	bucket.Status.BucketARN = fmt.Sprintf("arn:aws:s3:::%s", bucket.Spec.BucketName)
	bucket.Status.ObservedGeneration = bucket.Generation
	setBucketStatusCondition(&bucket.Status.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             metav1.ConditionTrue,
		Reason:             "Reconciled",
		Message:            "Bucket is reconciled",
		ObservedGeneration: bucket.Generation,
	})

	if err := r.Status().Update(ctx, bucket); err != nil {
		return ctrl.Result{}, fmt.Errorf("update reconciled bucket status: %w", err)
	}
	return ctrl.Result{}, nil
}

func (r *S3BucketReconciler) s3ClientForBucket(
	ctx context.Context,
	bucket *awsv1alpha1.S3Bucket,
	deleting bool,
) (*s3.Client, ctrl.Result, error) {
	if r.S3ClientFactory == nil {
		return nil, ctrl.Result{}, errors.New("S3 client factory is required")
	}

	clientCtx, cancel := context.WithTimeout(ctx, awsOperationTimeout)
	defer cancel()

	s3Client, err := r.S3ClientFactory.ClientForTargetAccount(
		clientCtx,
		bucket.Spec.TargetAWSAccountID,
		bucket.Spec.Region,
	)
	if err == nil {
		return s3Client, ctrl.Result{}, nil
	}

	logf.FromContext(ctx).Error(err, "failed to create cross-account Amazon S3 client",
		"region", bucket.Spec.Region,
		"targetAWSAccountID", bucket.Spec.TargetAWSAccountID,
	)

	if errors.Is(err, awsclient.ErrTargetAWSAccountNotAllowed) {
		if !deleting {
			bucket.Status.Phase = "Failed"
		}
		bucket.Status.ObservedGeneration = bucket.Generation
		setBucketStatusCondition(&bucket.Status.Conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionFalse,
			Reason:             "TargetAccountNotAllowed",
			Message:            "Target AWS account is not allowed by the controller",
			ObservedGeneration: bucket.Generation,
		})
		if statusErr := r.Status().Update(ctx, bucket); statusErr != nil {
			return nil, ctrl.Result{}, fmt.Errorf("update target account denial status: %w", statusErr)
		}
		return nil, ctrl.Result{}, nil
	}

	if !deleting {
		bucket.Status.Phase = "Failed"
	}
	bucket.Status.ObservedGeneration = bucket.Generation
	setBucketStatusCondition(&bucket.Status.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             metav1.ConditionFalse,
		Reason:             "AWSClientInitFailed",
		Message:            "Unable to assume the target AWS account role",
		ObservedGeneration: bucket.Generation,
	})
	if statusErr := r.Status().Update(ctx, bucket); statusErr != nil {
		return nil, ctrl.Result{}, fmt.Errorf("update AWS client failure status: %w", statusErr)
	}
	return nil, ctrl.Result{RequeueAfter: 30 * time.Second}, nil
}

func (r *S3BucketReconciler) recordBucketFailure(
	ctx context.Context,
	bucket *awsv1alpha1.S3Bucket,
	reason string,
	message string,
	requeueAfter time.Duration,
) (ctrl.Result, error) {
	bucket.Status.Phase = "Failed"
	bucket.Status.ObservedGeneration = bucket.Generation
	setBucketStatusCondition(&bucket.Status.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: bucket.Generation,
	})
	if err := r.Status().Update(ctx, bucket); err != nil {
		return ctrl.Result{}, fmt.Errorf("update bucket failure status: %w", err)
	}
	return ctrl.Result{RequeueAfter: requeueAfter}, nil
}

func setBucketStatusCondition(conditions *[]metav1.Condition, condition metav1.Condition) {
	condition.LastTransitionTime = metav1.Now()
	meta.SetStatusCondition(conditions, condition)
}

func ensureBucketExists(
	ctx context.Context,
	s3Client S3BucketAPI,
	bucketName string,
	region string,
	expectedBucketOwner string,
) (bool, error) {
	_, err := s3Client.HeadBucket(ctx, &s3.HeadBucketInput{
		Bucket:              aws.String(bucketName),
		ExpectedBucketOwner: aws.String(expectedBucketOwner),
	})
	if err == nil {
		return false, nil
	}
	if !isBucketNotFoundError(err) {
		return false, err
	}

	in := &s3.CreateBucketInput{Bucket: aws.String(bucketName)}
	// For us-east-1, LocationConstraint must be omitted.
	if region != "us-east-1" {
		in.CreateBucketConfiguration = &s3types.CreateBucketConfiguration{
			LocationConstraint: s3types.BucketLocationConstraint(region),
		}
	}

	_, err = s3Client.CreateBucket(ctx, in)
	if err == nil {
		return true, nil
	}

	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && apiErr.ErrorCode() == "BucketAlreadyOwnedByYou" {
		return false, nil
	}

	return false, err
}

func reconcileBucketVersioning(
	ctx context.Context,
	s3Client S3BucketAPI,
	bucketName string,
	expectedBucketOwner string,
	enabled bool,
) error {
	out, err := s3Client.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{
		Bucket:              aws.String(bucketName),
		ExpectedBucketOwner: aws.String(expectedBucketOwner),
	})
	if err != nil {
		return err
	}

	want := s3types.BucketVersioningStatusSuspended
	if enabled {
		want = s3types.BucketVersioningStatusEnabled
	}

	if out.Status == want {
		return nil
	}

	_, err = s3Client.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{
		Bucket:              aws.String(bucketName),
		ExpectedBucketOwner: aws.String(expectedBucketOwner),
		VersioningConfiguration: &s3types.VersioningConfiguration{
			Status: want,
		},
	})
	return err
}

func reconcileBucketTags(
	ctx context.Context,
	s3Client S3BucketAPI,
	bucketName string,
	expectedBucketOwner string,
	tags map[string]string,
) error {
	if len(tags) == 0 {
		// Best-effort delete (no-op if none set).
		_, err := s3Client.DeleteBucketTagging(ctx, &s3.DeleteBucketTaggingInput{
			Bucket:              aws.String(bucketName),
			ExpectedBucketOwner: aws.String(expectedBucketOwner),
		})
		if err != nil && !isBucketNotFoundError(err) {
			return err
		}
		return nil
	}

	awsTags := make([]s3types.Tag, 0, len(tags))
	for k, v := range tags {
		awsTags = append(awsTags, s3types.Tag{Key: aws.String(k), Value: aws.String(v)})
	}

	_, err := s3Client.PutBucketTagging(ctx, &s3.PutBucketTaggingInput{
		Bucket:              aws.String(bucketName),
		ExpectedBucketOwner: aws.String(expectedBucketOwner),
		Tagging: &s3types.Tagging{
			TagSet: awsTags,
		},
	})
	return err
}

func deleteBucketIfExists(
	ctx context.Context,
	s3Client S3BucketAPI,
	bucketName string,
	expectedBucketOwner string,
	forceDelete bool,
) error {
	_, err := s3Client.HeadBucket(ctx, &s3.HeadBucketInput{
		Bucket:              aws.String(bucketName),
		ExpectedBucketOwner: aws.String(expectedBucketOwner),
	})
	if err != nil {
		if isBucketNotFoundError(err) {
			return nil
		}
		return err
	}

	if forceDelete {
		if err := deleteAllBucketObjectVersions(ctx, s3Client, bucketName, expectedBucketOwner); err != nil {
			return err
		}
	}

	_, err = s3Client.DeleteBucket(ctx, &s3.DeleteBucketInput{
		Bucket:              aws.String(bucketName),
		ExpectedBucketOwner: aws.String(expectedBucketOwner),
	})
	if err != nil && isBucketNotFoundError(err) {
		return nil
	}
	return err
}

func deleteAllBucketObjectVersions(
	ctx context.Context,
	s3Client S3BucketAPI,
	bucketName string,
	expectedBucketOwner string,
) error {
	paginator := s3.NewListObjectVersionsPaginator(s3Client, &s3.ListObjectVersionsInput{
		Bucket:              aws.String(bucketName),
		ExpectedBucketOwner: aws.String(expectedBucketOwner),
	})

	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return err
		}

		objects := make([]s3types.ObjectIdentifier, 0, len(page.Versions)+len(page.DeleteMarkers))
		for _, v := range page.Versions {
			objects = append(objects, s3types.ObjectIdentifier{Key: v.Key, VersionId: v.VersionId})
		}
		for _, m := range page.DeleteMarkers {
			objects = append(objects, s3types.ObjectIdentifier{Key: m.Key, VersionId: m.VersionId})
		}

		if len(objects) == 0 {
			continue
		}

		_, err = s3Client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket:              aws.String(bucketName),
			ExpectedBucketOwner: aws.String(expectedBucketOwner),
			Delete: &s3types.Delete{
				Objects: objects,
				Quiet:   aws.Bool(true),
			},
		})
		if err != nil {
			return err
		}
	}

	return nil
}

func isBucketNotFoundError(err error) bool {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "NotFound", "NoSuchBucket":
			return true
		}
	}

	var respErr *smithyhttp.ResponseError
	if errors.As(err, &respErr) {
		if respErr.HTTPStatusCode() == 404 {
			return true
		}
	}

	return false
}

// SetupWithManager sets up the controller with the Manager.
func (r *S3BucketReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&awsv1alpha1.S3Bucket{}).
		Named("s3bucket").
		Complete(r)
}
