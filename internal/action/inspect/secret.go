package inspect

// secret.go keeps a Secret's values out of the text kubetui renders for it. The
// yaml view and the edit buffer show each data value as a placeholder that
// names its size and its key and nothing else. An edit gets the real values
// back from memory just before it is applied, so they are never written to the
// editor's temp file. The reveal drill-in (enter on a secret row) reads the
// real values straight from the cache and shows them only on demand.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/kubectl/pkg/describe"
	"sigs.k8s.io/yaml"
)

// isSecret reports whether obj is a core v1 Secret: typed, as the informer cache
// holds one, or unstructured, as the dynamic client returns one. Only group ""
// counts. A custom resource that happens to be called Secret has a schema of its
// own, so its fields mean something else and are left alone.
func isSecret(obj runtime.Object) bool {
	switch o := obj.(type) {
	case *corev1.Secret:
		return true
	case *unstructured.Unstructured:
		gvk := o.GroupVersionKind()
		return gvk.Group == "" && gvk.Kind == "Secret"
	}
	return false
}

// secretYAML renders a Secret, already deep-copied, with its values masked, and
// returns what it masked. It goes through the object's map form. A typed
// Secret's data is map[string][]byte, which YAML encodes as base64, so a
// placeholder set on the typed object showed as the base64 of its own text: a
// value that looks real and would be applied as the new value if the buffer
// were saved. In the map form each value is a string and the placeholder shows
// as itself. sigs.k8s.io/yaml routes both forms through JSON, so the rest of
// the text is what the typed object renders.
func secretYAML(obj runtime.Object) (string, *secretValues, error) {
	m, err := toMap(obj)
	if err != nil {
		return "", nil, err
	}
	masked := maskSecret(m)
	b, err := yaml.Marshal(m)
	if err != nil {
		return "", nil, err
	}
	return string(b), masked, nil
}

// toMap returns obj's map form. An unstructured object already is one, and the
// caller's copy is used as it is.
func toMap(obj runtime.Object) (map[string]any, error) {
	if u, ok := obj.(*unstructured.Unstructured); ok {
		return u.Object, nil
	}
	return runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
}

// placeholder is what the data value under key, n bytes long, shows as. It is
// plain text, not base64, so it reads as what it is. '<', ':' and ' ' are
// outside the base64 alphabet, so the API server rejects it as a data value if
// one is ever sent back.
//
// It names its key so that restore can tell it from the placeholder of any
// other key. A size alone does not: two keys of the same size, which is common
// for generated keys and tokens, would have the same text, and a placeholder
// moved, copied or swapped onto the other key would get that key's old value
// put back, with the edit reported as applied.
func placeholder(key string, n int) string {
	return fmt.Sprintf("<redacted: %d bytes of %s>", n, key)
}

// placeholderRE matches any text placeholder can produce, and the older form
// without the key, so that one pasted back in is caught too.
var placeholderRE = regexp.MustCompile(`^<redacted: [0-9]+ bytes( of .*)?>$`)

// base64Marker prefixes a data value that is already base64. A data value in
// the edit buffer is plain text by default, and restore encodes it, so an
// operator never encodes a value by hand. A value that starts with the marker
// is taken as the base64 of the bytes to store, validated here so the error
// names the key instead of coming back from the server. The marker never
// collides with a placeholder, which starts with '<'.
const base64Marker = "base64:"

// secretValues is what maskSecret took out of a Secret: each data value as the
// API carries it (base64), with the placeholder that replaced it, and the
// resourceVersion they were read at. It is held in memory only, for as long as
// the edit that needs it.
type secretValues struct {
	resourceVersion string
	data            map[string]maskedValue
}

// maskedValue is one masked data entry.
type maskedValue struct {
	encoded     string // the original value, base64
	placeholder string // the text written in its place
}

// maskSecret masks the values in a Secret's map form, in place, and returns
// them. Each data value becomes placeholder(its key, its size). stringData is
// dropped: the API server never returns it, and a placeholder there would be
// stored as the literal text if applied. The last-applied annotation is dropped too,
// because client-side kubectl apply keeps every value in it again. The engine
// already strips that annotation from the cache, so this matters for a Secret
// read straight from the API.
func maskSecret(m map[string]any) *secretValues {
	masked := &secretValues{data: map[string]maskedValue{}}
	delete(m, "stringData")
	if md, ok := m["metadata"].(map[string]any); ok {
		masked.resourceVersion, _ = md["resourceVersion"].(string)
		if ann, ok := md["annotations"].(map[string]any); ok {
			delete(ann, corev1.LastAppliedConfigAnnotation)
			if len(ann) == 0 {
				delete(md, "annotations")
			}
		}
	}
	data, _ := m["data"].(map[string]any)
	for k, v := range data {
		if enc, ok := v.(string); ok {
			ph := placeholder(k, decodedLen(enc))
			data[k] = ph
			masked.data[k] = maskedValue{encoded: enc, placeholder: ph}
		}
	}
	return masked
}

// decodedLen is the size of the value a base64 data entry holds. The API server
// only returns valid base64. Anything else is sized as if it were valid, since
// the size is only a label.
func decodedLen(enc string) int {
	if b, err := base64.StdEncoding.DecodeString(enc); err == nil {
		return len(b)
	}
	return base64.StdEncoding.DecodedLen(len(enc))
}

// validBase64 reports whether s is base64 the API server accepts in a data
// value: standard encoding, padded.
func validBase64(s string) bool {
	_, err := base64.StdEncoding.DecodeString(s)
	return err == nil
}

// Restore takes an edited object, as the JSON the YAML buffer converts to, and
// returns the JSON to apply in its place, or an error if it must not be applied.
type Restore func(edited []byte) ([]byte, error)

// restore is the Restore for a masked Secret. A data value that is still the
// placeholder written for its key gets the original value back. Any other value
// is the user's new one, typed as plain text, and is base64-encoded here: a
// changed value is applied, a new key is added, and a deleted key is left out.
// To paste ready-made base64 instead, prefix it with base64Marker; the prefix
// is validated and stripped. stringData, which the server merges into data as
// plain text, passes through.
//
// A placeholder that cannot be put back is an error, and nothing is applied.
// That covers a placeholder under a key that had no value (a renamed or new
// key), one that is not the placeholder its key was written with (one moved,
// copied or swapped from another key, or a size retyped), and one moved into
// stringData, where it would be stored as the literal text. Errors name the
// first such key in sorted order. They end the "apply NAME: " toast, a single
// footer line cut to the terminal width, so each says what to do in few enough
// words to fit 80 columns whole for a short name and key.
//
// When any value is put back, metadata.resourceVersion is set to the version
// the values were read at, even if the line was deleted from the buffer. A
// server-side apply that carries a resourceVersion is refused with a conflict
// unless it matches the stored object, so a restored value can never be
// written over one that changed since the edit began. A value the user typed
// is theirs alone, so an edit that only encodes such values pins nothing
// stale and the JSON goes without it.
func (v *secretValues) restore(edited []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(edited))
	dec.UseNumber() // keep integers exact instead of rounding them through float64
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		// Not an object (an emptied buffer is null): there is nothing to put
		// back, and the server rejects it with its own message.
		return edited, nil
	}

	if sd, ok := obj["stringData"].(map[string]any); ok {
		for _, k := range slices.Sorted(maps.Keys(sd)) {
			if s, ok := sd[k].(string); ok && placeholderRE.MatchString(s) {
				return nil, fmt.Errorf("stringData.%s is a placeholder — enter the plain value", k)
			}
		}
	}

	data, _ := obj["data"].(map[string]any)
	restored, rewrote := false, false
	for _, k := range slices.Sorted(maps.Keys(data)) {
		s, ok := data[k].(string)
		if !ok {
			continue // the user's own non-string value: the server explains
		}
		if !placeholderRE.MatchString(s) {
			switch enc, marked := strings.CutPrefix(s, base64Marker); {
			case !marked:
				data[k] = base64.StdEncoding.EncodeToString([]byte(s))
			case !validBase64(enc):
				return nil, fmt.Errorf("data.%s after %q is not base64", k, base64Marker)
			default:
				data[k] = enc
			}
			rewrote = true
			continue
		}
		orig, had := v.data[k]
		switch {
		case !had:
			return nil, fmt.Errorf("data.%s is still redacted — type a value or delete it", k)
		case s != orig.placeholder:
			return nil, fmt.Errorf("data.%s has a wrong placeholder — retype the value", k)
		}
		data[k] = orig.encoded
		restored = true
	}
	if !restored && !rewrote {
		return edited, nil
	}

	if restored && v.resourceVersion != "" {
		md, _ := obj["metadata"].(map[string]any)
		if md == nil {
			md = map[string]any{}
			obj["metadata"] = md
		}
		md["resourceVersion"] = v.resourceVersion
	}
	return json.Marshal(obj)
}

// secretDescriber is kubectl's Secret describer, reading through cs, with the
// one value it prints in clear text sized like the rest. kubectl prints each
// data value as its size, except data.token of a Secret of type
// kubernetes.io/service-account-token, which it prints whole: a bearer token
// for the account, on screen under d. sizedTokenSecrets swaps that value for
// the text "N bytes" as the describer reads it, so the page shows the line
// kubectl prints for any other value, and nothing else changes.
func secretDescriber(cs kubernetes.Interface) describe.ResourceDescriber {
	return &describe.SecretDescriber{Interface: sizedTokenClient{cs}}
}

// sizedTokenClient is cs with its Secrets read through sizedTokenSecrets.
type sizedTokenClient struct{ kubernetes.Interface }

func (c sizedTokenClient) CoreV1() corev1client.CoreV1Interface {
	return sizedTokenCore{c.Interface.CoreV1()}
}

type sizedTokenCore struct{ corev1client.CoreV1Interface }

func (c sizedTokenCore) Secrets(namespace string) corev1client.SecretInterface {
	return sizedTokenSecrets{c.CoreV1Interface.Secrets(namespace)}
}

// sizedTokenSecrets returns a service-account-token Secret with its token
// replaced by its size. The Secret is the one decoded for this call, so the
// change reaches nothing else.
type sizedTokenSecrets struct{ corev1client.SecretInterface }

func (s sizedTokenSecrets) Get(ctx context.Context, name string, opts metav1.GetOptions) (*corev1.Secret, error) {
	secret, err := s.SecretInterface.Get(ctx, name, opts)
	if err != nil || secret == nil || secret.Type != corev1.SecretTypeServiceAccountToken {
		return secret, err
	}
	if tok, ok := secret.Data[corev1.ServiceAccountTokenKey]; ok {
		secret.Data[corev1.ServiceAccountTokenKey] = []byte(fmt.Sprintf("%d bytes", len(tok)))
	}
	return secret, nil
}
