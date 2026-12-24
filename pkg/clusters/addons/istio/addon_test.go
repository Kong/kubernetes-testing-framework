package istio

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kong/kubernetes-testing-framework/internal/utils"
)

func TestInstallCommand(t *testing.T) {
	testCases := []struct {
		name     string
		builder  *Builder
		expected string
	}{
		{
			name:     "default",
			builder:  NewBuilder(),
			expected: "istioctl install -y",
		},
		{
			name:     "with hub",
			builder:  NewBuilder().WithHub("docker.io/istio"),
			expected: "istioctl install -y --set hub=docker.io/istio",
		},
		{
			name: "with hub and install args",
			builder: NewBuilder().
				WithHub("docker.io/istio").
				WithInstallArgs("--readiness-timeout=3m").
				WithInstallArgs("--set", "values.global.imagePullPolicy=IfNotPresent"),
			expected: "istioctl install -y --set hub=docker.io/istio --readiness-timeout=3m --set values.global.imagePullPolicy=IfNotPresent",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, tc.builder.Build().installCommand())
		})
	}
}

func TestWaitForDeployJob(t *testing.T) {
	const jobName = "istio-deploy"

	job := func(status batchv1.JobStatus) *batchv1.Job {
		return &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: jobName, Namespace: utils.AdminNamespace},
			Status:     status,
		}
	}
	jobPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName + "-abcde",
			Namespace: utils.AdminNamespace,
			Labels:    map[string]string{"job-name": jobName},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:         jobName,
				RestartCount: 1,
				State: corev1.ContainerState{
					Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off restarting"},
				},
			}},
		},
	}

	testCases := []struct {
		name            string
		objects         []runtime.Object
		timeout         time.Duration
		expectedErrPart []string
	}{
		{
			name:    "succeeded",
			objects: []runtime.Object{job(batchv1.JobStatus{Succeeded: 1})},
			timeout: time.Second,
		},
		{
			name: "failed",
			objects: []runtime.Object{
				job(batchv1.JobStatus{
					Failed: 3,
					Conditions: []batchv1.JobCondition{{
						Type:    batchv1.JobFailed,
						Status:  corev1.ConditionTrue,
						Reason:  "BackoffLimitExceeded",
						Message: "Job has reached the specified backoff limit",
					}},
				}),
				jobPod,
			},
			timeout: 5 * time.Second,
			expectedErrPart: []string{
				"istio deployment job " + utils.AdminNamespace + "/" + jobName + " failed: BackoffLimitExceeded",
				"pod " + utils.AdminNamespace + "/" + jobPod.Name,
				"restarts=1 waiting=CrashLoopBackOff (back-off restarting)",
				"logs (previous=true)",
				"logs (previous=false)",
			},
		},
		{
			name:    "context done while job is still running",
			objects: []runtime.Object{job(batchv1.JobStatus{Active: 1}), jobPod},
			timeout: 2 * time.Second,
			expectedErrPart: []string{
				"context completed while waiting for istio deployment job to finish",
				"pod " + utils.AdminNamespace + "/" + jobPod.Name,
				"logs (previous=true)",
			},
		},
		{
			name:    "context done without job pods",
			objects: []runtime.Object{job(batchv1.JobStatus{})},
			timeout: 2 * time.Second,
			expectedErrPart: []string{
				"context completed while waiting for istio deployment job to finish",
				"no pods found for job " + utils.AdminNamespace + "/" + jobName,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), tc.timeout)
			defer cancel()

			a := NewBuilder().Build()
			a.istioDeployJob = job(batchv1.JobStatus{})

			err := a.waitForDeployJob(ctx, fake.NewClientset(tc.objects...))
			if len(tc.expectedErrPart) == 0 {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			for _, part := range tc.expectedErrPart {
				require.ErrorContains(t, err, part)
			}
		})
	}
}
