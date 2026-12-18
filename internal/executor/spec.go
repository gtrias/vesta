package executor

// Spec is what to run for one Deployment. launch builds it; the executor runs it.
type Spec struct {
	Name      string // Deployment name = recipe Short(); Stop, Usage and Events use it
	Argv      []string
	Dir       string
	Env       []string // "K=V"
	Container string   // docker container name of a container launch, so a stop can reach it; "" for a host launch
	APIKey    string   // the key the engine was told to require, sent to it as a Bearer token; "" when it runs open. The executor ignores it
	// NeedMiB is the card memory the engine needs, in MiB, when it may share the card with others (a Group, ADR 0021): the
	// executor then holds it to that much and leaves other Deployments that declared a need running while all needs fit.
	// 0 is the whole card, so the start drains the others.
	NeedMiB uint64
	Log     string // file receiving the engine's stdout and stderr, appended to (the caller keeps its size down); "" discards them
	Ready   *Ready // how Vesta tells the engine serves its model; nil is GET /v1/models listing a loaded model. The executor ignores it
}

// Ready is the probe of an engine whose GET /v1/models says too little (cookbook.ReadyProbe): wait for GET Health to
// answer 200 and, when Warm, for one one-token completion to be answered, then serve the model named Model.
type Ready struct {
	Health string
	Model  string
	Warm   bool
}

// ContainerLabel is the docker label a container launch carries, set to its Deployment name. An executor finds a
// Deployment's container by it, also once no lease names the Deployment: the container of a docker client that was
// killed keeps running on its own.
const ContainerLabel = "vesta.deployment"
