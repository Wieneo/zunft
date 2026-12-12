package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/utils/ptr"
)

// Kubernetes runs each run as a Job in a namespace of its own (zunft-runs): the runner image as a
// non-root user without capabilities or a service account token, with limits, and the run's
// deadline as the Job's own time limit. The namespace's network policy lets run pods reach only
// Zunft's internal ports; nothing else in the cluster, no internet.
type Kubernetes struct {
	Client    kubernetes.Interface
	Namespace string
	Image     string
	// ServiceAccount the run pods use, without API access; "" for the namespace's default.
	ServiceAccount string
	CPU            resource.Quantity
	Memory         resource.Quantity
	// Storage is the pod's ephemeral storage: the clone and build caches.
	Storage resource.Quantity
	// RuntimeClass, e.g. "gvisor" for a stronger sandbox; "" for the cluster's default.
	RuntimeClass     string
	ImagePullSecrets []string
	// Probe is the public address the runner must not reach before it starts (its isolation
	// check); empty skips the check.
	Probe string
	// Poll is how often the Job's state is read.
	Poll time.Duration
}

// KubernetesConfig configures NewKubernetes.
type KubernetesConfig struct {
	Namespace, Image, ServiceAccount, RuntimeClass string
	CPU, Memory, Storage                           string
	ImagePullSecrets                               []string
	Probe                                          string
}

// NewKubernetes connects with the pod's service account in a cluster, or with the kubeconfig
// (KUBECONFIG, ~/.kube/config) outside one.
func NewKubernetes(c KubernetesConfig) (*Kubernetes, error) {
	conf, err := rest.InClusterConfig()
	if errors.Is(err, rest.ErrNotInCluster) {
		conf, err = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
			clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{}).ClientConfig()
	}
	if err != nil {
		return nil, fmt.Errorf("kubernetes: %w", err)
	}
	client, err := kubernetes.NewForConfig(conf)
	if err != nil {
		return nil, err
	}
	k := &Kubernetes{
		Client: client, Namespace: c.Namespace, Image: c.Image, ServiceAccount: c.ServiceAccount,
		RuntimeClass: c.RuntimeClass, ImagePullSecrets: c.ImagePullSecrets, Probe: c.Probe, Poll: 2 * time.Second,
	}
	for _, q := range []struct {
		name, value string
		into        *resource.Quantity
	}{{"CPU", c.CPU, &k.CPU}, {"memory", c.Memory, &k.Memory}, {"storage", c.Storage, &k.Storage}} {
		if *q.into, err = resource.ParseQuantity(q.value); err != nil {
			return nil, fmt.Errorf("kubernetes: the runs' %s %q: %w", q.name, q.value, err)
		}
	}
	return k, nil
}

func (*Kubernetes) Name() string { return "kubernetes" }

// JobName is the Job of a run.
func JobName(s Spec) string { return jobName(s.RunID) }

func jobName(id uuid.UUID) string { return "zunft-run-" + id.String() }

// runnerUID is the runner image's user (images/runner/Dockerfile).
const runnerUID = 10001

// Job is the Job that runs one run.
func (k *Kubernetes) Job(s Spec, deadline time.Time) *batchv1.Job {
	labels := map[string]string{
		"app.kubernetes.io/name": "zunft-run", "app.kubernetes.io/managed-by": "zunft", "zunft.run": s.RunID.String(),
	}
	// The worker stops the run at its deadline; this is the backstop if the worker is gone.
	active := int64(time.Until(deadline).Seconds()) + 60
	return k.job(JobName(s), labels, nil, []corev1.EnvVar{
		tokenEnv("ZUNFT_RUN_TOKEN", JobName(s)),
		{Name: "ZUNFT_RUN_URL", Value: s.URL},
		{Name: "ZUNFT_RUN_GIT_URL", Value: s.GitURL},
		{Name: "ZUNFT_RUN_DIR", Value: "/home/agent/work"},
		{Name: "HOME", Value: "/home/agent"},
		{Name: "ZUNFT_RUN_ISOLATION_PROBE", Value: k.Probe},
	}, active)
}

// FetchJob is the Job that runs one fetch sandbox (D99). Its pods carry the label
// app.kubernetes.io/name=zunft-fetch, which the runs' namespace lets reach the internet.
func (k *Kubernetes) FetchJob(f FetchSpec) *batchv1.Job {
	labels := map[string]string{
		"app.kubernetes.io/name": "zunft-fetch", "app.kubernetes.io/managed-by": "zunft", "zunft.fetch": f.RequestID.String(),
	}
	return k.job(fetchJobName(f.RequestID), labels, []string{"zunft", "fetch"}, []corev1.EnvVar{
		tokenEnv("ZUNFT_FETCH_TOKEN", fetchJobName(f.RequestID)),
		{Name: "ZUNFT_FETCH_URL", Value: f.URL},
		{Name: "HOME", Value: "/home/agent"},
	}, int64(f.Timeout.Seconds())+60)
}

func fetchJobName(id uuid.UUID) string { return "zunft-fetch-" + id.String() }

// tokenKey is where a sandbox's token is in its Secret.
const tokenKey = "token"

// tokenEnv takes a sandbox's token from the Secret named like its Job. The token isn't written
// into the Job or the pod, which more people in a cluster may read than its Secrets.
func tokenEnv(name, secret string) corev1.EnvVar {
	return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: secret}, Key: tokenKey,
	}}}
}

// createJob creates a Job with the Secret that holds its token. The Secret comes first, since the
// pod can't start without it, and then belongs to the Job: it goes when the Job goes, also when
// the cluster removes a finished Job on its own. A Job created already, by this worker or
// another, is fine.
func (k *Kubernetes) createJob(ctx context.Context, j *batchv1.Job, token string) error {
	secrets := k.Client.CoreV1().Secrets(k.Namespace)
	_, err := secrets.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: j.Name, Namespace: k.Namespace, Labels: j.Labels},
		Type:       corev1.SecretTypeOpaque,
		StringData: map[string]string{tokenKey: token},
	}, metav1.CreateOptions{})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("the token's Secret: %w", err)
	}
	created, err := k.Client.BatchV1().Jobs(k.Namespace).Create(ctx, j, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	if err != nil {
		k.deleteJob(j.Name) // the Secret, that is
		return err
	}
	owner, err := json.Marshal(map[string]any{"metadata": map[string]any{"ownerReferences": []metav1.OwnerReference{{
		APIVersion: "batch/v1", Kind: "Job", Name: created.Name, UID: created.UID,
	}}}})
	if err != nil {
		return err
	}
	if _, err := secrets.Patch(ctx, j.Name, types.MergePatchType, owner, metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("give the token's Secret to its Job: %w", err)
	}
	return nil
}

// job builds a locked-down Job from the runner image: command replaces its entrypoint, if set.
func (k *Kubernetes) job(name string, labels map[string]string, command []string, env []corev1.EnvVar, active int64) *batchv1.Job {
	var pullSecrets []corev1.LocalObjectReference
	for _, name := range k.ImagePullSecrets {
		if name = strings.TrimSpace(name); name != "" {
			pullSecrets = append(pullSecrets, corev1.LocalObjectReference{Name: name})
		}
	}
	var runtimeClass *string
	if k.RuntimeClass != "" {
		runtimeClass = &k.RuntimeClass
	}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: k.Namespace, Labels: labels},
		Spec: batchv1.JobSpec{
			BackoffLimit:            ptr.To(int32(0)),
			ActiveDeadlineSeconds:   &active,
			TTLSecondsAfterFinished: ptr.To(int32(600)),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					RestartPolicy:                 corev1.RestartPolicyNever,
					ServiceAccountName:            k.ServiceAccount,
					AutomountServiceAccountToken:  ptr.To(false),
					EnableServiceLinks:            ptr.To(false),
					RuntimeClassName:              runtimeClass,
					ImagePullSecrets:              pullSecrets,
					TerminationGracePeriodSeconds: ptr.To(int64(10)),
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To(int64(runnerUID)), RunAsGroup: ptr.To(int64(runnerUID)),
						FSGroup:        ptr.To(int64(runnerUID)),
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					},
					Containers: []corev1.Container{{
						Name:            "runner",
						Image:           k.Image,
						ImagePullPolicy: corev1.PullIfNotPresent,
						Command:         command,
						Env:             env,
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU: k.CPU, corev1.ResourceMemory: k.Memory,
								corev1.ResourceEphemeralStorage: resource.MustParse("1Gi"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU: k.CPU, corev1.ResourceMemory: k.Memory, corev1.ResourceEphemeralStorage: k.Storage,
							},
						},
						SecurityContext: &corev1.SecurityContext{
							AllowPrivilegeEscalation: ptr.To(false),
							RunAsNonRoot:             ptr.To(true),
							Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
						},
					}},
				},
			},
		},
	}
}

// pullFailures are pod states that won't get better by waiting.
var pullFailures = map[string]bool{
	"ErrImagePull": true, "ImagePullBackOff": true, "InvalidImageName": true,
	"CreateContainerConfigError": true, "CreateContainerError": true,
}

// Run starts the run, waits until it ends, and removes it.
func (k *Kubernetes) Run(ctx context.Context, s Spec) (string, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(6 * time.Hour)
	}
	if err := k.Start(ctx, s, deadline); err != nil {
		return "", err
	}
	// Remove it even when ctx is done: a stopped run leaves nothing behind.
	defer k.Stop(s.RunID)
	out, err := k.Wait(ctx, s.RunID)
	if ctx.Err() != nil {
		return k.logs(jobName(s.RunID)), errors.Join(ctx.Err(), errors.New("stopped"))
	}
	return out, err
}

// Start creates the run's Job; one created already, by this worker or another, is fine.
func (k *Kubernetes) Start(ctx context.Context, s Spec, deadline time.Time) error {
	if err := k.createJob(ctx, k.Job(s, deadline), s.Token); err != nil {
		return fmt.Errorf("create the run's Job: %w", err)
	}
	return nil
}

// Stop deletes the run's Job, its pod and its token.
func (k *Kubernetes) Stop(id uuid.UUID) { k.deleteJob(jobName(id)) }

// deleteJob deletes a Job with its pod, and the Secret with its token: the cluster removes that
// with the Job, but not if the Job was never created or the Secret never became the Job's.
func (k *Kubernetes) deleteJob(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	background := metav1.DeletePropagationBackground
	_ = k.Client.BatchV1().Jobs(k.Namespace).Delete(ctx, name, metav1.DeleteOptions{
		PropagationPolicy: &background, GracePeriodSeconds: ptr.To(int64(10)),
	})
	_ = k.Client.CoreV1().Secrets(k.Namespace).Delete(ctx, name, metav1.DeleteOptions{})
}

// Fetch runs a fetch sandbox as a Job, waits until it ends, and removes it.
func (k *Kubernetes) Fetch(ctx context.Context, f FetchSpec) (string, error) {
	j := k.FetchJob(f)
	if err := k.createJob(ctx, j, f.Token); err != nil {
		return "", fmt.Errorf("create the fetch's Job: %w", err)
	}
	defer k.deleteJob(j.Name)
	out, err := k.waitJob(ctx, j.Name, "fetch command")
	if ctx.Err() != nil {
		return k.logs(j.Name), errors.Join(ctx.Err(), errors.New("stopped"))
	}
	return out, err
}

// ErrGone: the run's Job was deleted while waiting for it.
var ErrGone = errors.New("the run's Job was deleted")

// Wait polls the run's Job until it ends. When ctx is done first, the Job goes on.
func (k *Kubernetes) Wait(ctx context.Context, id uuid.UUID) (string, error) {
	return k.waitJob(ctx, jobName(id), "runner")
}

// waitJob polls a Job until it ends; program names what ran in it, for errors.
func (k *Kubernetes) waitJob(ctx context.Context, job, program string) (string, error) {
	tick := time.NewTicker(k.Poll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-tick.C:
		}
		j, err := k.Client.BatchV1().Jobs(k.Namespace).Get(ctx, job, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return "", ErrGone
		}
		if err != nil {
			continue // the API server may be briefly unavailable; the deadline still holds
		}
		pod, _ := k.pod(ctx, job)
		switch {
		case j.Status.Succeeded > 0:
			return k.logs(job), nil
		case j.Status.Failed > 0 || jobFailed(j):
			out := k.logs(job)
			if code, ok := exitCode(pod); ok {
				return out, fmt.Errorf("the %s exited with %d", program, code)
			}
			return out, fmt.Errorf("the Job failed: %s", failReason(j))
		}
		if pod != nil {
			for _, cs := range pod.Status.ContainerStatuses {
				if w := cs.State.Waiting; w != nil && pullFailures[w.Reason] {
					return "", fmt.Errorf("the pod can't start: %s: %s", w.Reason, w.Message)
				}
			}
		}
	}
}

// pod returns the run's pod, if it exists yet.
func (k *Kubernetes) pod(ctx context.Context, job string) (*corev1.Pod, error) {
	pods, err := k.Client.CoreV1().Pods(k.Namespace).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + job})
	if err != nil || len(pods.Items) == 0 {
		return nil, err
	}
	return &pods.Items[0], nil
}

func jobFailed(j *batchv1.Job) bool {
	for _, c := range j.Status.Conditions {
		if c.Type == batchv1.JobFailed && c.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

func failReason(j *batchv1.Job) string {
	for _, c := range j.Status.Conditions {
		if c.Type == batchv1.JobFailed {
			return strings.TrimSpace(c.Reason + " " + c.Message)
		}
	}
	return "no reason given"
}

func exitCode(p *corev1.Pod) (int32, bool) {
	if p == nil {
		return 0, false
	}
	for _, cs := range p.Status.ContainerStatuses {
		if t := cs.State.Terminated; t != nil {
			return t.ExitCode, true
		}
	}
	return 0, false
}

// logs returns the end of the run pod's output.
func (k *Kubernetes) logs(job string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pod, err := k.pod(ctx, job)
	if err != nil || pod == nil {
		return ""
	}
	rc, err := k.Client.CoreV1().Pods(k.Namespace).GetLogs(pod.Name, &corev1.PodLogOptions{TailLines: ptr.To(int64(200)), LimitBytes: ptr.To(int64(1 << 20))}).Stream(ctx)
	if err != nil {
		return ""
	}
	defer rc.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, rc)
	return tail(buf.String())
}

var _ Resumable = (*Kubernetes)(nil)
