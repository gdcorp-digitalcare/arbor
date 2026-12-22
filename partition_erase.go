package arbor

import (
	"context"
	"errors"
	"fmt"

	"github.com/loaapp/arbor/module"
)

// partitionModules is the module registry as a partition's erase reaches
// it (usecase.PartitionEraser): every module that keeps state across a
// partition (module.PartitionDeleter) removes it, each in turn; one
// module's failure does not stop the others, and the erase made again
// finishes it.
type partitionModules struct{ r *module.Registry }

// QuiescePartition asks every module whose own work holds sessions open in
// the partition (module.PartitionQuiescer) to end it; as the deletes, one
// module's failure does not stop the others.
func (p partitionModules) QuiescePartition(ctx context.Context, app, partition string) error {
	var errs []error
	for _, name := range p.r.Names() {
		m, _ := p.r.Get(name)
		q, ok := m.(module.PartitionQuiescer)
		if !ok {
			continue
		}
		if err := q.QuiescePartition(ctx, app, partition); err != nil {
			errs = append(errs, fmt.Errorf("module %s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

func (p partitionModules) DeletePartition(ctx context.Context, app, partition string) error {
	var errs []error
	for _, name := range p.r.Names() {
		m, _ := p.r.Get(name)
		d, ok := m.(module.PartitionDeleter)
		if !ok {
			continue
		}
		if err := d.DeletePartition(ctx, app, partition); err != nil {
			errs = append(errs, fmt.Errorf("module %s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}
