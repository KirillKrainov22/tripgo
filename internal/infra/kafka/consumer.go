//go:generate go tool mockgen -source=${GOFILE} -destination=mocks_test.go -package=kafka_test
package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/metric"
)

type (
	handler interface {
		Handle(context.Context, *kgo.Record) error
	}
	Consumer struct {
		client        *kgo.Client
		handler       handler
		timeout       time.Duration
		workers       int
		logger        *slog.Logger
		retryInterval time.Duration
		abort         context.CancelFunc
		stop          context.CancelFunc
		done          chan struct{}
		callback      metric.Registration
		mu            sync.Mutex
		partitions    map[partitionKey]*partitionWorker
		slots         chan struct{}
		processCtx    context.Context
		stopping      bool
		workerWG      sync.WaitGroup
		failures      chan error
	}
)

type (
	partitionKey struct {
		topic     string
		partition int32
	}
	partitionWorker struct {
		ctx    context.Context
		cancel context.CancelFunc
		jobs   chan []*kgo.Record
		done   chan struct{}
	}
)

func NewConsumer(brokers []string, topic, group string, workers int, timeout, retryInterval time.Duration, handler handler, meter metric.Meter, logger *slog.Logger, options ...kgo.Opt) (*Consumer, error) {
	consumer := &Consumer{handler: handler, workers: workers, timeout: timeout, retryInterval: retryInterval, logger: logger, done: make(chan struct{}), partitions: make(map[partitionKey]*partitionWorker), slots: make(chan struct{}, workers), failures: make(chan error, workers)}
	opts := append([]kgo.Opt{kgo.SeedBrokers(brokers...), kgo.ConsumeTopics(topic), kgo.ConsumerGroup(group), kgo.DisableAutoCommit(), kgo.OnPartitionsAssigned(consumer.assign), kgo.OnPartitionsRevoked(consumer.revoke), kgo.OnPartitionsLost(consumer.revoke), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart())}, options...)
	client, err := kgo.NewClient(opts...)
	if err != nil {
		return nil, err
	}
	admin := kadm.NewClient(client)
	gauge, err := meter.Int64ObservableGauge("tripgo.consumer.lag")
	if err != nil {
		client.Close()
		return nil, err
	}
	callback, err := meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		groups, err := admin.Lag(ctx, group)
		if err != nil {
			return err
		}
		if err := groups.Error(); err != nil {
			return err
		}
		var total int64
		for _, groupLag := range groups {
			for _, partitions := range groupLag.Lag {
				for _, partition := range partitions {
					if partition.Err != nil {
						return partition.Err
					}
					total += partition.Lag
				}
			}
		}
		observer.ObserveInt64(gauge, total)
		return nil
	}, gauge)
	if err != nil {
		client.Close()
		return nil, err
	}
	consumer.client = client
	consumer.callback = callback
	return consumer, nil
}

func (c *Consumer) Start(ctx context.Context) <-chan error {
	pollCtx, stop := context.WithCancel(ctx)
	c.stop = stop
	processCtx, abort := context.WithCancel(context.WithoutCancel(ctx))
	c.abort = abort
	c.processCtx = processCtx
	errors := make(chan error, 1)
	go func() {
		defer close(c.done)
		defer abort()
		defer c.Close()
		c.logger.InfoContext(ctx, "Kafka consumer started")
		defer c.logger.InfoContext(ctx, "Kafka consumer stopped")
		errors <- c.run(pollCtx, processCtx)
	}()
	return errors
}

// A partition has one bounded queue and one sequential worker. Only workers
// holding a shared slot execute an operation, so a slow partition cannot stop
// the others and parallelism is limited across all assigned partitions.
func (c *Consumer) assign(_ context.Context, client *kgo.Client, assigned map[string][]int32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopping {
		return
	}
	for topic, partitions := range assigned {
		for _, partition := range partitions {
			key := partitionKey{topic: topic, partition: partition}
			if _, exists := c.partitions[key]; exists {
				continue
			}
			ctx, cancel := context.WithCancel(c.processCtx)
			worker := &partitionWorker{ctx: ctx, cancel: cancel, jobs: make(chan []*kgo.Record, 1), done: make(chan struct{})}
			c.partitions[key] = worker
			c.workerWG.Go(func() { c.work(key, worker) })
		}
	}
	client.ResumeFetchPartitions(assigned)
}

func (c *Consumer) revoke(_ context.Context, _ *kgo.Client, revoked map[string][]int32) {
	c.mu.Lock()
	var stopped []*partitionWorker
	for topic, partitions := range revoked {
		for _, partition := range partitions {
			key := partitionKey{topic: topic, partition: partition}
			if worker, ok := c.partitions[key]; ok {
				delete(c.partitions, key)
				worker.cancel()
				stopped = append(stopped, worker)
			}
		}
	}
	c.mu.Unlock()
	for _, worker := range stopped {
		<-worker.done
	}
}

func (c *Consumer) run(pollCtx, processCtx context.Context) (runErr error) {
	defer func() {
		c.mu.Lock()
		c.stopping = true
		for _, worker := range c.partitions {
			close(worker.jobs)
		}
		c.mu.Unlock()
		if runErr != nil {
			c.abort()
		}
		c.workerWG.Wait()
		select {
		case err := <-c.failures:
			runErr = errors.Join(runErr, err)
		default:
		}
	}()
	for {
		fetches := c.client.PollRecords(pollCtx, c.workers)
		if pollCtx.Err() != nil {
			return nil
		}
		for _, failure := range fetches.Errors() {
			c.logger.WarnContext(pollCtx, "Kafka fetch failed", "error", failure.Err)
		}
		fetches.EachPartition(func(partition kgo.FetchTopicPartition) {
			if len(partition.Records) == 0 {
				return
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			worker, ok := c.partitions[partitionKey{topic: partition.Topic, partition: partition.Partition}]
			if !ok {
				return
			} // Ownership was revoked after this poll; the new owner will replay.
			c.client.PauseFetchPartitions(map[string][]int32{partition.Topic: {partition.Partition}})
			worker.jobs <- partition.Records
		})
		select {
		case err := <-c.failures:
			return err
		default:
		}
		if processCtx.Err() != nil {
			return processCtx.Err()
		}
	}
}

func (c *Consumer) work(key partitionKey, worker *partitionWorker) {
	defer close(worker.done)
	defer worker.cancel()
	for {
		select {
		case <-worker.ctx.Done():
			return
		case records, ok := <-worker.jobs:
			if !ok {
				return
			}
			for _, record := range records {
				select {
				case <-worker.ctx.Done():
					return
				case c.slots <- struct{}{}:
				}
				err := c.process(worker.ctx, record)
				<-c.slots
				if err != nil {
					if worker.ctx.Err() == nil {
						c.failures <- fmt.Errorf("process Kafka record: %w", err)
						c.stop()
						c.abort()
					}
					return
				}
			}
			c.mu.Lock()
			if c.partitions[key] == worker {
				c.client.ResumeFetchPartitions(map[string][]int32{key.topic: {key.partition}})
			}
			c.mu.Unlock()
		}
	}
}

func (c *Consumer) Stop(ctx context.Context) error {
	c.stop()
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		c.abort()
		return ctx.Err()
	}
}

func (c *Consumer) process(ctx context.Context, record *kgo.Record) error {
	attemptCtx, cancel := context.WithTimeout(ctx, c.timeout)
	err := c.handler.Handle(attemptCtx, record)
	cancel()
	if err != nil {
		var delivery interface{ Retry(context.Context) error }
		if !errors.As(err, &delivery) {
			return err
		}
		if err := c.retry(ctx, delivery.Retry); err != nil {
			return err
		}
	}
	return c.retry(ctx, func(ctx context.Context) error { return c.client.CommitRecords(ctx, record) })
}

func (c *Consumer) retry(ctx context.Context, operation func(context.Context) error) error {
	for {
		attemptCtx, cancel := context.WithTimeout(ctx, c.timeout)
		err := operation(attemptCtx)
		cancel()
		if err == nil {
			return nil
		}
		c.logger.WarnContext(ctx, "Kafka delivery awaiting broker recovery", "error", err)
		timer := time.NewTimer(c.retryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (c *Consumer) Close() { _ = c.callback.Unregister(); c.client.Close() }
