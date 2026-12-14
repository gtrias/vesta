package telemetry

import (
	"context"
)

// nvidiaSource is the GPUSource of a Host with NVIDIA cards: the CSV of nvidia-smi (query), parsed.
type nvidiaSource struct {
	query func(context.Context) (string, error)
	smi   *smiStream // stopped by Close
}

// Read queries nvidia-smi once and parses its CSV. A failed query is returned as it is: its text carries the
// gpu-lost and NVML messages the Sampler classifies.
func (n *nvidiaSource) Read(ctx context.Context) ([]Reading, error) {
	out, err := n.query(ctx)
	if err != nil {
		return nil, err
	}
	return parseGPUCSV(out)
}

// Close ends the stream.
func (n *nvidiaSource) Close() error {
	if n.smi != nil {
		n.smi.setActive(false)
	}
	return nil
}
