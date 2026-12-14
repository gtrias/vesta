package executor

// Spec is what to run for one Deployment. launch builds it; the executor runs it.
type Spec struct {
	Name      string // Deployment name = recipe Short(); Stop, Usage and Events use it
	Argv      []string
	Dir       string
	Env       []string // "K=V"
	Container string   // docker container name of a container launch, so a stop can reach it; "" for a host launch
	APIKey    string   // the key the engine was told to require, sent to it as a Bearer token; "" when it runs open. The executor ignores it
	Log       string   // file receiving the engine's stdout and stderr, appended to (the caller keeps its size down); "" discards them
}

// ContainerLabel is the docker label a container launch carries, set to its Deployment name. An executor finds a
// Deployment's container by it, also once no lease names the Deployment: the container of a docker client that was
// killed keeps running on its own.
const ContainerLabel = "vesta.deployment"
