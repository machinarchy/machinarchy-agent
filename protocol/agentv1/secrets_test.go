package agentv1

import (
	"bytes"
	"testing"
)

func TestExecSecretsLine(t *testing.T) {
	input, err := SealExec(testKey(1), samplePrivilegedExecRequest())
	if err != nil {
		t.Fatal(err)
	}
	if request, secrets := CutExecSecrets(input); !bytes.Equal(request, input) || secrets != nil {
		t.Fatalf("without secrets = %q, %q", request, secrets)
	}
	whole, err := AppendExecSecrets(input, []byte(`{"values":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	request, secrets := CutExecSecrets(whole)
	if !bytes.Equal(request, input) || string(secrets) != `{"values":[]}` {
		t.Fatalf("with secrets = %q, %q", request, secrets)
	}
	for name, bad := range map[string][]byte{"empty": nil, "two lines": []byte("a\nb"), "too large": make([]byte, MaxSecretValuesBytes+1)} {
		if _, err := AppendExecSecrets(input, bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
