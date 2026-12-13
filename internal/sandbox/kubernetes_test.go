package sandbox

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func testKube() (*Kubernetes, *fake.Clientset) {
	c := fake.NewClientset()
	return &Kubernetes{
		Client: c, Namespace: "zunft-runs", Image: "ghcr.io/zunft-org/zunft-runner:1", ServiceAccount: "zunft-run",
		CPU: resource.MustParse("2"), Memory: resource.MustParse("4Gi"), Storage: resource.MustParse("10Gi"),
		Poll: 10 * time.Millisecond,
	}, c
}

// The run pod is locked down: no service account token, no capabilities, non-root, limits, and
// the run's deadline. Its own token comes from a Secret, not from the Job's text.
func TestJobSpec(t *testing.T) {
	k, _ := testKube()
	k.RuntimeClass = "gvisor"
	s := Spec{RunID: uuid.New(), Token: "zrt_secret", URL: "http://zunft.zunft.svc:8071", GitURL: "http://zunft-worker.zunft.svc:8071"}
	j := k.Job(s, time.Now().Add(time.Hour))
	pod := j.Spec.Template.Spec
	c := pod.Containers[0]
	switch {
	case j.Namespace != "zunft-runs" || j.Name != "zunft-run-"+s.RunID.String():
		t.Errorf("job %s/%s", j.Namespace, j.Name)
	case *j.Spec.BackoffLimit != 0 || *j.Spec.ActiveDeadlineSeconds < 3600 || *j.Spec.ActiveDeadlineSeconds > 3700:
		t.Errorf("backoff %d, active deadline %d", *j.Spec.BackoffLimit, *j.Spec.ActiveDeadlineSeconds)
	case *pod.AutomountServiceAccountToken || *pod.EnableServiceLinks || pod.ServiceAccountName != "zunft-run":
		t.Error("run pods get no service account token and no service links")
	case !*pod.SecurityContext.RunAsNonRoot || *pod.SecurityContext.RunAsUser != 10001 || pod.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault:
		t.Errorf("pod security: %+v", pod.SecurityContext)
	case *c.SecurityContext.AllowPrivilegeEscalation || c.SecurityContext.Capabilities.Drop[0] != "ALL":
		t.Errorf("container security: %+v", c.SecurityContext)
	case c.Resources.Limits.Memory().String() != "4Gi" || c.Resources.Limits.StorageEphemeral().String() != "10Gi":
		t.Errorf("limits: %v", c.Resources.Limits)
	case *pod.RuntimeClassName != "gvisor":
		t.Error("runtime class")
	}
	env := map[string]string{}
	for _, e := range c.Env {
		env[e.Name] = e.Value
		if e.Name == "ZUNFT_RUN_TOKEN" && (e.ValueFrom == nil || e.ValueFrom.SecretKeyRef.Name != j.Name || e.ValueFrom.SecretKeyRef.Key != "token") {
			t.Errorf("the run's token must come from the Secret named like the Job: %+v", e)
		}
	}
	if env["ZUNFT_RUN_URL"] != s.URL || env["ZUNFT_RUN_GIT_URL"] != s.GitURL {
		t.Errorf("env: %v", env)
	}
	if spec, _ := json.Marshal(j); strings.Contains(string(spec), "zrt_secret") {
		t.Error("the run's token is written into the Job")
	}
}

// A run's token is in a Secret that belongs to the run's Job, and is gone when the run is stopped.
func TestRunTokenSecret(t *testing.T) {
	k, c := testKube()
	s := Spec{RunID: uuid.New(), Token: "zrt_secret"}
	if err := k.Start(t.Context(), s, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	sec, err := c.CoreV1().Secrets("zunft-runs").Get(t.Context(), JobName(s), metav1.GetOptions{})
	if err != nil || sec.StringData["token"] != "zrt_secret" {
		t.Fatalf("the token's Secret: %+v, %v", sec, err)
	}
	if len(sec.OwnerReferences) != 1 || sec.OwnerReferences[0].Kind != "Job" || sec.OwnerReferences[0].Name != JobName(s) {
		t.Errorf("the Secret must belong to the Job, to go when it goes: %+v", sec.OwnerReferences)
	}
	// Started again, by another worker: fine, and still one of each.
	if err := k.Start(t.Context(), s, time.Now().Add(time.Hour)); err != nil {
		t.Errorf("a second start: %v", err)
	}
	k.Stop(s.RunID)
	if _, err := c.CoreV1().Secrets("zunft-runs").Get(t.Context(), JobName(s), metav1.GetOptions{}); err == nil {
		t.Error("a stopped run's token stays in the cluster")
	}
}

// finishJob plays the cluster: once the Job exists, its pod ends with the exit code.
func finishJob(t *testing.T, c *fake.Clientset, name string, code int32) {
	t.Helper()
	ctx := context.Background()
	for i := 0; ; i++ {
		j, err := c.BatchV1().Jobs("zunft-runs").Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			_, _ = c.CoreV1().Pods("zunft-runs").Create(ctx, &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: name + "-x", Namespace: "zunft-runs", Labels: map[string]string{"job-name": name}},
				Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code}},
				}}},
			}, metav1.CreateOptions{})
			if code == 0 {
				j.Status.Succeeded = 1
			} else {
				j.Status.Failed = 1
			}
			_, _ = c.BatchV1().Jobs("zunft-runs").UpdateStatus(ctx, j, metav1.UpdateOptions{})
			return
		}
		if i > 500 {
			t.Error("the Job was never created")
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRunJob(t *testing.T) {
	for _, tc := range []struct {
		code int32
		err  string
	}{{0, ""}, {1, "the runner exited with 1"}} {
		k, c := testKube()
		s := Spec{RunID: uuid.New(), Token: "zrt_x"}
		go finishJob(t, c, JobName(s), tc.code)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		out, err := k.Run(ctx, s)
		cancel()
		if (err == nil) != (tc.err == "") || (err != nil && !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("exit %d: err %v, want %q", tc.code, err, tc.err)
		}
		if out != "fake logs" {
			t.Errorf("exit %d: output %q", tc.code, out)
		}
		// The Job is gone afterwards.
		if jobs, _ := c.BatchV1().Jobs("zunft-runs").List(t.Context(), metav1.ListOptions{}); len(jobs.Items) != 0 {
			t.Errorf("exit %d: %d Jobs left", tc.code, len(jobs.Items))
		}
	}
}

func TestRunJobStops(t *testing.T) {
	k, c := testKube()
	s := Spec{RunID: uuid.New()}
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	if _, err := k.Run(ctx, s); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Errorf("err = %v", err)
	}
	if jobs, _ := c.BatchV1().Jobs("zunft-runs").List(t.Context(), metav1.ListOptions{}); len(jobs.Items) != 0 {
		t.Error("a stopped run's Job must be deleted")
	}
}

func TestRunJobImagePull(t *testing.T) {
	k, c := testKube()
	s := Spec{RunID: uuid.New()}
	go func() {
		for {
			if _, err := c.BatchV1().Jobs("zunft-runs").Get(context.Background(), JobName(s), metav1.GetOptions{}); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		_, _ = c.CoreV1().Pods("zunft-runs").Create(context.Background(), &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "zunft-runs", Labels: map[string]string{"job-name": JobName(s)}},
			Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "not found"}},
			}}},
		}, metav1.CreateOptions{})
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := k.Run(ctx, s); err == nil || !strings.Contains(err.Error(), "ImagePullBackOff") {
		t.Errorf("err = %v", err)
	}
}

// A worker that stops leaves the run going; another one waits for the same Job; a second Start
// is fine.
func TestJobOutlivesItsWorker(t *testing.T) {
	k, c := testKube()
	s := Spec{RunID: uuid.New(), Token: "zrt_x"}
	deadline := time.Now().Add(time.Hour)
	if err := k.Start(t.Context(), s, deadline); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(t.Context(), s, deadline); err != nil {
		t.Errorf("a second start: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	if _, err := k.Wait(ctx, s.RunID); err != context.DeadlineExceeded {
		t.Errorf("wait until the worker stops: %v", err)
	}
	cancel()
	if jobs, _ := c.BatchV1().Jobs("zunft-runs").List(t.Context(), metav1.ListOptions{}); len(jobs.Items) != 1 {
		t.Fatalf("the Job must outlive the worker that waited: %d", len(jobs.Items))
	}
	go finishJob(t, c, JobName(s), 0)
	if out, err := k.Wait(t.Context(), s.RunID); err != nil || out != "fake logs" {
		t.Errorf("the next worker's wait: %q, %v", out, err)
	}
	k.Stop(s.RunID)
	k.Stop(s.RunID) // gone already: fine
	if _, err := k.Wait(t.Context(), s.RunID); err != ErrGone {
		t.Errorf("wait for a deleted Job: %v", err)
	}
}

// A fetch sandbox's pod: locked down like a run's, with the fetch's own label (which lets it
// reach the internet), its own command, and only the fetch's token.
func TestFetchJobSpec(t *testing.T) {
	k, c := testKube()
	f := FetchSpec{RequestID: uuid.New(), Token: "zft_secret", URL: "http://10.0.0.7:8071", Timeout: 30 * time.Minute}
	j := k.FetchJob(f)
	pod := j.Spec.Template.Spec
	ct := pod.Containers[0]
	switch {
	case j.Name != "zunft-fetch-"+f.RequestID.String() || pod.Containers[0].Image != k.Image:
		t.Errorf("job %s, image %s", j.Name, ct.Image)
	case j.Spec.Template.Labels["app.kubernetes.io/name"] != "zunft-fetch":
		t.Errorf("labels %v", j.Spec.Template.Labels)
	case strings.Join(ct.Command, " ") != "zunft fetch":
		t.Errorf("command %v", ct.Command)
	case *pod.AutomountServiceAccountToken || !*pod.SecurityContext.RunAsNonRoot || ct.SecurityContext.Capabilities.Drop[0] != "ALL":
		t.Error("fetch pods are locked down like runs")
	case *j.Spec.ActiveDeadlineSeconds != 30*60+60:
		t.Errorf("active deadline %d", *j.Spec.ActiveDeadlineSeconds)
	}
	env := map[string]*corev1.EnvVar{}
	for i, e := range ct.Env {
		env[e.Name] = &ct.Env[i]
	}
	if tok := env["ZUNFT_FETCH_TOKEN"]; tok == nil || tok.Value != "" || tok.ValueFrom.SecretKeyRef.Name != j.Name ||
		env["ZUNFT_FETCH_URL"].Value != f.URL || env["ZUNFT_RUN_TOKEN"] != nil {
		t.Errorf("env: %+v", ct.Env)
	}

	// Run: the Job ends well, its output comes back, and it's removed.
	done := make(chan struct{})
	go func() {
		defer close(done)
		finishJob(t, c, j.Name, 0)
	}()
	if _, err := k.Fetch(t.Context(), f); err != nil {
		t.Fatal(err)
	}
	<-done
	if _, err := c.BatchV1().Jobs(k.Namespace).Get(t.Context(), j.Name, metav1.GetOptions{}); err == nil {
		t.Error("the Job stays")
	}
	if _, err := c.CoreV1().Secrets(k.Namespace).Get(t.Context(), j.Name, metav1.GetOptions{}); err == nil {
		t.Error("the fetch's token stays")
	}
}
