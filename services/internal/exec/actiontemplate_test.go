package exec_test

import (
	"context"
	"testing"

	"github.com/helmsman/helmsman/internal/exec"
)

func TestActionTemplate_RendersInterpolation(t *testing.T) {
	a := exec.NewActionTemplate()
	node := exec.NodeView{
		ID: "t1", Type: "action.template",
		Config: map[string]any{"template": "Hello {{n1.name}} ({{n1.id}})"},
	}
	inputs := exec.Inputs{"n1": exec.Output{"name": "world", "id": float64(42)}}
	out, err := a.Execute(context.Background(), node, inputs)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out["rendered"] != "Hello world (42)" {
		t.Errorf("rendered = %q, want %q", out["rendered"], "Hello world (42)")
	}
}

func TestActionTemplate_MissingTemplateConfigIsPermanent(t *testing.T) {
	a := exec.NewActionTemplate()
	node := exec.NodeView{ID: "t1", Type: "action.template", Config: map[string]any{}}
	_, err := a.Execute(context.Background(), node, nil)
	if exec.Classify(err) != exec.ClassConfig {
		t.Fatalf("expected ClassConfig, got %v (err=%v)", exec.Classify(err), err)
	}
}

func TestActionTemplate_NonStringTemplateIsPermanent(t *testing.T) {
	a := exec.NewActionTemplate()
	node := exec.NodeView{
		ID: "t1", Type: "action.template",
		Config: map[string]any{"template": float64(7)},
	}
	_, err := a.Execute(context.Background(), node, nil)
	if exec.Classify(err) != exec.ClassConfig {
		t.Fatalf("expected ClassConfig, got %v (err=%v)", exec.Classify(err), err)
	}
}

func TestActionTemplate_MissingFieldRefIsTemplateError(t *testing.T) {
	a := exec.NewActionTemplate()
	node := exec.NodeView{
		ID: "t1", Type: "action.template",
		Config: map[string]any{"template": "{{n1.missing}}"},
	}
	inputs := exec.Inputs{"n1": exec.Output{"present": "x"}}
	_, err := a.Execute(context.Background(), node, inputs)
	if exec.Classify(err) != exec.ClassTemplate {
		t.Fatalf("expected ClassTemplate, got %v (err=%v)", exec.Classify(err), err)
	}
}
