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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	awsv1alpha1 "github.com/d-padmanabhan/s3-bucket-operator/api/v1alpha1"
)

var _ = Describe("S3Bucket Controller", func() {
	Context("When reconciling a resource", func() {
		const resourceName = "test-resource"

		ctx := context.Background()

		typeNamespacedName := types.NamespacedName{
			Name:      resourceName,
			Namespace: "default",
		}
		s3bucket := &awsv1alpha1.S3Bucket{}

		BeforeEach(func() {
			By("creating the custom resource for the Kind S3Bucket")
			err := k8sClient.Get(ctx, typeNamespacedName, s3bucket)
			if err != nil && errors.IsNotFound(err) {
				resource := &awsv1alpha1.S3Bucket{
					ObjectMeta: metav1.ObjectMeta{
						Name:      resourceName,
						Namespace: "default",
					},
					Spec: awsv1alpha1.S3BucketSpec{
						BucketName:         "acme-test-bucket-123456",
						Region:             "us-east-1",
						TargetAWSAccountID: "111122223333",
						Versioning:         false,
						ForceDelete:        false,
						Tags:               map[string]string{"env": "test"},
					},
				}
				Expect(k8sClient.Create(ctx, resource)).To(Succeed())
			}
		})

		AfterEach(func() {
			resource := &awsv1alpha1.S3Bucket{}
			err := k8sClient.Get(ctx, typeNamespacedName, resource)
			if errors.IsNotFound(err) {
				return
			}
			Expect(err).NotTo(HaveOccurred())

			// The reconciler adds a finalizer; clear it to avoid a stuck deletion in tests.
			resource.Finalizers = nil
			Expect(k8sClient.Update(ctx, resource)).To(Succeed())

			By("Cleanup the specific resource instance S3Bucket")
			Expect(k8sClient.Delete(ctx, resource)).To(Succeed())
		})
		It("should successfully reconcile the resource", func() {
			By("Reconciling the created resource")
			controllerReconciler := &S3BucketReconciler{
				Client:          k8sClient,
				Scheme:          k8sClient.Scheme(),
				S3ClientFactory: &recordingS3ClientFactory{client: s3.New(s3.Options{Region: "us-east-1"})},
			}

			_, err := controllerReconciler.Reconcile(ctx, reconcile.Request{
				NamespacedName: typeNamespacedName,
			})
			Expect(err).NotTo(HaveOccurred())

			updated := &awsv1alpha1.S3Bucket{}
			Expect(k8sClient.Get(ctx, typeNamespacedName, updated)).To(Succeed())
			Expect(updated.Finalizers).To(ContainElement(s3BucketFinalizer))
		})
	})

	Context("When validating the target AWS account", func() {
		It("requires a target account ID", func() {
			resource := &awsv1alpha1.S3Bucket{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "missing-target-account",
					Namespace: "default",
				},
				Spec: awsv1alpha1.S3BucketSpec{
					BucketName: "acme-missing-account-123456",
					Region:     "us-east-1",
				},
			}

			Expect(k8sClient.Create(ctx, resource)).NotTo(Succeed())
		})

		It("rejects an invalid account ID", func() {
			resource := &awsv1alpha1.S3Bucket{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "invalid-target-account",
					Namespace: "default",
				},
				Spec: awsv1alpha1.S3BucketSpec{
					BucketName:         "acme-invalid-account-123456",
					Region:             "us-east-1",
					TargetAWSAccountID: "not-an-account",
				},
			}

			Expect(k8sClient.Create(ctx, resource)).NotTo(Succeed())
		})

		It("prevents changing the target account after creation", func() {
			resource := &awsv1alpha1.S3Bucket{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "immutable-target-account",
					Namespace: "default",
				},
				Spec: awsv1alpha1.S3BucketSpec{
					BucketName:         "acme-immutable-account-123456",
					Region:             "us-east-1",
					TargetAWSAccountID: "111122223333",
				},
			}
			Expect(k8sClient.Create(ctx, resource)).To(Succeed())
			DeferCleanup(func() {
				Expect(k8sClient.Delete(ctx, resource)).To(Succeed())
			})

			resource.Spec.TargetAWSAccountID = "444455556666"
			Expect(k8sClient.Update(ctx, resource)).NotTo(Succeed())
		})
	})
})
