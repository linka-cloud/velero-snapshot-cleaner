package velero_snapshot_cleaner

import (
	"context"

	vsv1 "github.com/kubernetes-csi/external-snapshotter/client/v7/apis/volumesnapshot/v1"
	velerov1 "github.com/vmware-tanzu/velero/pkg/apis/velero/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	veleroBackupNameLabel = "velero.io/backup-name"
	velero                = "velero"
)

var _ reconcile.Reconciler = (*Reconciler)(nil)

// +kubebuilder:rbac:groups=snapshot.storage.k8s.io,resources=volumesnapshotcontents,verbs=get;list;watch;patch;delete
// +kubebuilder:rbac:groups=snapshot.storage.k8s.io,resources=volumesnapshots,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups=velero.io,resources=backups,verbs=get;list;watch

type Reconciler struct {
	client.Client
}

func (r *Reconciler) Reconcile(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	var vsc vsv1.VolumeSnapshotContent
	if err := r.Get(ctx, request.NamespacedName, &vsc); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}
	if vsc.DeletionTimestamp != nil {
		log.Info("skipping volume snapshot content because it is marked for deletion")
		return reconcile.Result{}, nil
	}
	// we only care about volume snapshot content that are created by velero's backup
	if vsc.Labels == nil || vsc.Labels[veleroBackupNameLabel] == "" {
		log.V(5).Info("skipping volume snapshot content because it is not created by velero's backup")
		return reconcile.Result{}, nil
	}
	// we don't care about volume snapshot content that are still referenced by a velero backup
	if err := r.Get(ctx, client.ObjectKey{Name: vsc.Labels[veleroBackupNameLabel], Namespace: velero}, &velerov1.Backup{}); !apierrors.IsNotFound(err) {
		return ctrl.Result{}, err
	}
	// ensure the content is deleted
	if vsc.Spec.DeletionPolicy != vsv1.VolumeSnapshotContentDelete {
		log.Info("patching volume snapshot content deletion policy to Delete")
		want := vsc.DeepCopy()
		want.Spec.DeletionPolicy = vsv1.VolumeSnapshotContentDelete
		if err := r.Patch(ctx, want, client.MergeFrom(&vsc)); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}
	// remove the snapshot if it still exists
	if vsc.Spec.VolumeSnapshotRef.Kind == "VolumeSnapshot" {
		vs := &vsv1.VolumeSnapshot{
			ObjectMeta: metav1.ObjectMeta{
				Name:      vsc.Spec.VolumeSnapshotRef.Name,
				Namespace: vsc.Spec.VolumeSnapshotRef.Namespace,
			},
		}
		log.Info("deleting volume snapshot", "namespace", vs.Namespace, "name", vs.Name)
		if err := r.Delete(ctx, vs); err != nil && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
	}
	// remove the volume snapshot content if it still exists (e.g. the volume snapshot has been deleted by velero)
	log.Info("deleting volume snapshot content")
	if err := r.Delete(ctx, &vsc); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	return ctrl.Result{}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.Client = mgr.GetClient()
	return ctrl.NewControllerManagedBy(mgr).
		For(&vsv1.VolumeSnapshotContent{}).
		WithEventFilter(predicate.Funcs{
			CreateFunc: func(e event.TypedCreateEvent[client.Object]) bool {
				return filter(e.Object)
			},
			DeleteFunc: func(e event.TypedDeleteEvent[client.Object]) bool {
				return filter(e.Object)
			},
			UpdateFunc: func(e event.TypedUpdateEvent[client.Object]) bool {
				return filter(e.ObjectNew)
			},
			GenericFunc: func(e event.TypedGenericEvent[client.Object]) bool {
				return filter(e.Object)
			},
		}).
		Watches(&velerov1.Backup{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, object client.Object) (out []reconcile.Request) {
			backup, ok := object.(*velerov1.Backup)
			if !ok {
				return nil
			}
			var list vsv1.VolumeSnapshotContentList
			if err := r.List(ctx, &list, &client.ListOptions{LabelSelector: labels.SelectorFromSet(map[string]string{veleroBackupNameLabel: backup.Name})}); err != nil {
				return nil
			}
			for _, item := range list.Items {
				out = append(out, reconcile.Request{
					NamespacedName: client.ObjectKey{
						Name: item.Name,
					},
				})
			}
			return out
		})).
		Complete(r)
}

func filter(o client.Object) bool {
	switch o := o.(type) {
	case *vsv1.VolumeSnapshotContent:
		return o.GetLabels()[veleroBackupNameLabel] != ""
	case *velerov1.Backup:
		return true
	default:
		return false
	}
}
