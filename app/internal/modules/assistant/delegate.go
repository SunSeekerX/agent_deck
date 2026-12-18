package assistant

import (
	"context"

	"agent_deck/internal/drivers/agents"
)

func DelegateSource(d registry.Delegate, dir string) Source {
	return Source{ID: "cli-" + d.ID + "-" + digest([]byte(d.Path)), Label: d.Name, Target: d.Path, Origin: SourceOriginCLI, Provider: d.Name, CLI: true, Generate: func(ctx context.Context, system, user string) (Answer, error) {
		v, err := d.Generate(ctx, dir, system+"\n"+user)
		if err != nil {
			return Answer{}, ErrCLI
		}
		return Answer{Text: v}, nil
	}}
}
