package gateway

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/luminyra/lane"
	"github.com/luminyra/obs/telemetry"
	"github.com/luminyra/sl"
	"go.opentelemetry.io/otel/metric"
)

// metrics caches the handles of telemetry.ProxyMetrics, whose label values
// come from the configuration and discovery.
type metrics struct {
	proxy    *telemetry.ProxyMetrics
	served   *servedCounter // nil if it could not be created
	refused  metric.Int64Counter
	limits   metric.Int64Counter
	routes   sync.Map // string -> *telemetry.ProxyRoute
	clusters sync.Map // string -> *telemetry.ProxyCluster
}

func newMetrics(ins *telemetry.Instruments) *metrics {
	return &metrics{proxy: ins.ProxyMetrics(), served: newServedCounter(ins.MeterProvider()), refused: newRefusedCounter(ins.MeterProvider()), limits: newLimitsCounter(ins.MeterProvider())}
}

func newLimitsCounter(mp metric.MeterProvider) metric.Int64Counter {
	c, err := mp.Meter("github.com/luminyra/quay").Int64Counter("quay.limits.refusals", metric.WithUnit("{request}"),
		metric.WithDescription("Requests that limits refused, before any route."))
	if err != nil {
		return nil
	}
	return c
}

// limited counts a request that never got to a route, whose metrics would
// count it.
func (m *metrics) limited(ctx context.Context) {
	if m != nil && m.limits != nil {
		m.limits.Add(ctx, 1)
	}
}

func (m *metrics) route(name string) *telemetry.ProxyRoute {
	if v, ok := m.routes.Load(name); ok {
		return v.(*telemetry.ProxyRoute)
	}
	v, _ := m.routes.LoadOrStore(name, m.proxy.Route(name))
	return v.(*telemetry.ProxyRoute)
}

func (m *metrics) cluster(name string) *telemetry.ProxyCluster {
	if v, ok := m.clusters.Load(name); ok {
		return v.(*telemetry.ProxyCluster)
	}
	v, _ := m.clusters.LoadOrStore(name, m.proxy.Cluster(name))
	return v.(*telemetry.ProxyCluster)
}

var errorTypes = map[lane.ErrorKind]telemetry.ProxyErrorType{
	lane.NoError:       telemetry.ProxyOK,
	lane.Timeout:       telemetry.ProxyTimeout,
	lane.Connect:       telemetry.ProxyConnect,
	lane.Reset:         telemetry.ProxyReset,
	lane.TLSError:      telemetry.ProxyTLS,
	lane.ProtocolError: telemetry.ProxyProtocol,
	lane.NoUpstream:    telemetry.ProxyNoUpstream,
	lane.Overflow:      telemetry.ProxyOverflow,
	lane.Canceled:      telemetry.ProxyCanceled,
	lane.NoRoute:       telemetry.ProxyOK,
	lane.BadRequest:    telemetry.ProxyOK,
	lane.Unready:       telemetry.ProxyOther,
}

// observer is lane's Observer. A transcoding request is observed twice: once
// as the client's, which counts for its route, and once as the internal call,
// which tells the cluster and endpoint.
type observer struct{ g *Gateway }

func (o *observer) Observe(r *http.Request, route string) func(lane.Result) {
	ctx := r.Context()
	internal := isInternal(ctx)
	// The internal call of a client's request, not one of quay's own such as
	// reflection.
	transcoded := internal && ctx.Value(originKey{}) != nil
	ro := rolloutOf(ctx)
	m := o.g.metrics
	var request telemetry.ProxyRequest
	if m != nil && !internal {
		if route == "" {
			route = "unmatched"
		}
		request = m.route(route).Start(ctx, r.Method)
	}
	return func(res lane.Result) {
		kind := errorTypes[res.Error]
		cluster := clusterName(res.Cluster)
		switch {
		case transcoded && cluster != "":
			sl.AddRequestAttrs(ctx, slog.String("cluster", cluster), slog.String("upstream", res.Endpoint))
		case !internal:
			attrs := []slog.Attr{slog.String("route", res.Route)}
			if cluster != "" {
				attrs = append(attrs, slog.String("cluster", cluster), slog.String("upstream", res.Endpoint))
			}
			if res.Error != lane.NoError {
				attrs = append(attrs, slog.String("proxy.error", res.Error.String()))
			}
			if res.GRPC {
				attrs = append(attrs, slog.Int("grpc.status", res.GRPCStatus))
			}
			sl.AddRequestAttrs(ctx, attrs...)
		}
		if m == nil {
			return
		}
		ctx := context.WithoutCancel(ctx)
		if !internal {
			if res.GRPC {
				request.EndRPC(ctx, res.GRPCStatus, kind)
			} else {
				request.End(ctx, res.Status, kind)
			}
		}
		if cluster == "" {
			return
		}
		if m.served != nil && (!internal || transcoded) {
			k := servedKey{route: strings.TrimPrefix(res.Route, internalRoutePrefix), cluster: cluster, reason: rolloutRoute, grpc: res.GRPC, code: res.Status}
			if res.GRPC {
				k.code = res.GRPCStatus
			}
			if ro != nil && ro.reason != "" {
				k.reason = ro.reason
			}
			if kind != telemetry.ProxyOK {
				k.errType = kind.String()
			}
			m.served.add(ctx, k)
		}
		c := m.cluster(cluster)
		for range res.Retries {
			c.Retry(ctx, errorTypes[res.RetryCause])
		}
		if kind != telemetry.ProxyOK && kind != telemetry.ProxyCanceled {
			c.Error(ctx, kind)
		}
	}
}
