/*
Copyright 2026 Flant JSC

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

package project

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"controller/apis/deckhouse.io/v1alpha3"
)

const (
	ReturnWebhookPath = "/validate/v1alpha3/projects/return"
	returnNamespace   = "d8-multitenancy-manager"
	returnKeyName     = "mtm-namespace-return-key"
)

// RegisterReturnKey provisions a single immutable key independently of the
// admission configuration. No admission request (including dry-run) writes it.
// A provisioning failure suspends transfers but not ordinary reconciliation.
func RegisterReturnKey(mgr manager.Manager) error {
	return mgr.Add(manager.RunnableFunc(func(ctx context.Context) error {
		for {
			err := ensureReturnKey(ctx, mgr.GetAPIReader(), mgr.GetClient())
			if err == nil {
				return nil
			}
			ctrl.LoggerFrom(ctx).Error(err, "cannot initialize namespace return signing key")
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Minute):
			}
		}
	}))
}

func ensureReturnKey(ctx context.Context, r client.Reader, w client.Writer) error {
	obj := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: returnNamespace, Name: returnKeyName}}
	if err := r.Get(ctx, client.ObjectKeyFromObject(obj), obj); !apierrors.IsNotFound(err) {
		return err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return fmt.Errorf("generate receipt key: %w", err)
	}
	obj.Immutable = ptr.To(true)
	obj.Data = map[string][]byte{"key": key}
	if err := w.Create(ctx, obj); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create receipt key: %w", err)
	}
	return nil
}

// Even a valid request needs the guard while it is outstanding. A webhook
// replacement with the same contract and a different UID or CA is safe.
func returnKey(ctx context.Context, r client.Reader) ([]byte, error) {
	cfg := new(admissionv1.ValidatingWebhookConfiguration)
	if err := r.Get(ctx, client.ObjectKey{Name: "d8-multitenancy-manager-webhook"}, cfg); err != nil {
		return nil, fmt.Errorf("check return admission: %w", err)
	}
	for _, w := range cfg.Webhooks {
		svc := w.ClientConfig.Service
		if w.Name != "project-return.multitenancy-webhook.deckhouse.io" || !cfg.DeletionTimestamp.IsZero() || svc == nil || svc.Namespace != returnNamespace || svc.Name != "multitenancy-manager" || ptr.Deref(svc.Path, "") != ReturnWebhookPath || ptr.Deref(w.FailurePolicy, admissionv1.Ignore) != admissionv1.Fail || len(w.ClientConfig.CABundle) == 0 {
			continue
		}
		sec := new(corev1.Secret)
		if err := r.Get(ctx, client.ObjectKey{Name: returnKeyName, Namespace: returnNamespace}, sec); err != nil {
			return nil, fmt.Errorf("check return key: %w", err)
		}
		if !ptr.Deref(sec.Immutable, false) || !sec.DeletionTimestamp.IsZero() || len(sec.Data["key"]) != 32 {
			return nil, fmt.Errorf("restore the original MTM return key")
		}
		return sec.Data["key"], nil
	}
	return nil, fmt.Errorf("restore the validating webhook for namespace returns")
}

// A restored annotation or a response to a server-side preview cannot serve
// as a receipt. The request contains both UIDs and the admitting Project RV.
// A subsequent promotion advances the generation, invalidating earlier receipts.
type returnPlan struct {
	Request     string                           `json:"request"`
	Generation  int64                            `json:"generation"`
	TemplateUID string                           `json:"templateUID"`
	Inputs      string                           `json:"inputs"`
	Revisions   []v1alpha3.NamespaceModeRevision `json:"revisions"`
	Objects     []returnedObject                 `json:"objects"`
}

func signPlan(plan returnPlan, key []byte) (string, error) {
	data, err := json.Marshal(plan)
	if err != nil {
		return "", fmt.Errorf("encode return plan: %w", err)
	}
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil)) + "." + string(data), nil
}

func verifyPlan(p *v1alpha3.Project, key []byte) (returnPlan, error) {
	receipt := p.Annotations[v1alpha3.ProjectAnnotationReturnReceipt]
	mac, raw, found := strings.Cut(receipt, ".")
	signature, err := hex.DecodeString(mac)
	h := hmac.New(sha256.New, key)
	h.Write([]byte(raw))
	var plan returnPlan
	if err != nil || !found || !hmac.Equal(signature, h.Sum(nil)) || json.Unmarshal([]byte(raw), &plan) != nil || plan.Request != p.Annotations[v1alpha3.ProjectAnnotationReturn] || plan.Generation != p.Generation || !strings.HasPrefix(plan.Request, string(p.UID)+"/") {
		return returnPlan{}, fmt.Errorf("cannot verify the admitted return for this Project generation")
	}
	return plan, nil
}
