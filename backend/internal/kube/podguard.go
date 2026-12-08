package kube

import (
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"dockerpilot/internal/envx"
)

// checkWorkload refuses pod templates that would give the workload root on the
// node: privileged containers, host namespaces, hostPath volumes and added
// capabilities. DOCKERPILOT_K8S_ALLOW_PRIVILEGED=1 turns the check off for
// clusters where operators are meant to ship node agents from the panel.
func checkWorkload(obj runtime.Object) error {
	if envx.Bool("K8S_ALLOW_PRIVILEGED") {
		return nil
	}
	var spec *corev1.PodSpec
	var kind, name string
	switch o := obj.(type) {
	case *appsv1.Deployment:
		spec, kind, name = &o.Spec.Template.Spec, "Deployment", o.Name
	case *appsv1.StatefulSet:
		spec, kind, name = &o.Spec.Template.Spec, "StatefulSet", o.Name
	case *appsv1.DaemonSet:
		spec, kind, name = &o.Spec.Template.Spec, "DaemonSet", o.Name
	case *corev1.Pod:
		spec, kind, name = &o.Spec, "Pod", o.Name
	default:
		return nil
	}
	if why := unsafePodSpec(spec); why != "" {
		return fmt.Errorf("%s/%s recusado: %s (defina DOCKERPILOT_K8S_ALLOW_PRIVILEGED=1 para permitir)", kind, name, why)
	}
	return nil
}

func unsafePodSpec(spec *corev1.PodSpec) string {
	if spec.HostPID || spec.HostIPC || spec.HostNetwork {
		return "usa namespace do host (hostPID/hostIPC/hostNetwork)"
	}
	for _, v := range spec.Volumes {
		if v.HostPath != nil {
			return "monta hostPath " + v.HostPath.Path
		}
	}
	all := append(append([]corev1.Container{}, spec.InitContainers...), spec.Containers...)
	for _, c := range spec.EphemeralContainers {
		all = append(all, corev1.Container(c.EphemeralContainerCommon))
	}
	for _, c := range all {
		sc := c.SecurityContext
		if sc == nil {
			continue
		}
		if sc.Privileged != nil && *sc.Privileged {
			return "container " + c.Name + " privilegiado"
		}
		if sc.Capabilities != nil && len(sc.Capabilities.Add) > 0 {
			return "container " + c.Name + " adiciona capabilities"
		}
	}
	return ""
}
