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
)

const (
	defaultMaxPollRecords = 64
	defaultPartitionBuf   = 256
	defaultLagInterval    = 5 * time.Second
	defaultCommitTimeout  = 3 * time.Second
	defaultDrainTimeout   = 10 * time.Second
	defaultProcessTimeout = 30 * time.Second
)

// обработчик одного входящего сообщения из кафки
type RecordHandler interface {
	Handle(ctx context.Context, rec *kgo.Record) error
}

type consumerMetrics interface {
	SetConsumerLag(ctx context.Context, lag int64)
}

// настройки консьюмер-группы для чтения топика команд
type ConsumerConfig struct {
	Brokers        []string
	Topic          string
	Group          string
	Handler        RecordHandler
	Metrics        consumerMetrics
	Logger         *slog.Logger
	LagInterval    time.Duration
	CommitTimeout  time.Duration
	DrainTimeout   time.Duration
	ProcessTimeout time.Duration
}

func partitionKey(topic string, partition int32) string {
	return fmt.Sprintf("%s:%d", topic, partition)
}

type partitionWorker struct {
	ch   chan *kgo.Record
	stop chan struct{}
	done chan struct{}
}

// консьюмер кафки с ручным коммитом и независимыми последовательными воркерами на партицию
type Consumer struct {
	client         *kgo.Client
	admin          *kadm.Client
	topic          string
	group          string
	handler        RecordHandler
	metrics        consumerMetrics
	logger         *slog.Logger
	lagInterval    time.Duration
	commitTimeout  time.Duration
	drainTimeout   time.Duration
	processTimeout time.Duration

	workersMu   sync.Mutex
	workers     map[string]*partitionWorker
	workerCtx   context.Context
	cancelForce context.CancelFunc
}

// создаём консьюмер-группу с отключённым автокоммитом и хуками ребалансировки партиций
func NewConsumer(cfg ConsumerConfig) (*Consumer, error) {
	if len(cfg.Brokers) == 0 {
		return nil, errors.New("kafka brokers are required")
	}
	if cfg.Topic == "" {
		return nil, errors.New("commands topic is required")
	}
	if cfg.Group == "" {
		return nil, errors.New("consumer group is required")
	}
	if cfg.Handler == nil {
		return nil, errors.New("record handler is required")
	}

	lagInterval := cfg.LagInterval
	if lagInterval <= 0 {
		lagInterval = defaultLagInterval
	}
	commitTimeout := cfg.CommitTimeout
	if commitTimeout <= 0 {
		commitTimeout = defaultCommitTimeout
	}
	drainTimeout := cfg.DrainTimeout
	if drainTimeout <= 0 {
		drainTimeout = defaultDrainTimeout
	}
	processTimeout := cfg.ProcessTimeout
	if processTimeout <= 0 {
		processTimeout = defaultProcessTimeout
	}

	c := &Consumer{
		topic:          cfg.Topic,
		group:          cfg.Group,
		handler:        cfg.Handler,
		metrics:        cfg.Metrics,
		logger:         cfg.Logger,
		lagInterval:    lagInterval,
		commitTimeout:  commitTimeout,
		drainTimeout:   drainTimeout,
		processTimeout: processTimeout,
		workers:        make(map[string]*partitionWorker),
	}

	cl, err := kgo.NewClient(
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumerGroup(cfg.Group),
		kgo.ConsumeTopics(cfg.Topic),
		kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(),
		kgo.OnPartitionsAssigned(c.onAssigned),
		kgo.OnPartitionsRevoked(c.onRevoked),
		kgo.OnPartitionsLost(c.onLost),
	)
	if err != nil {
		return nil, fmt.Errorf("create kafka consumer client: %w", err)
	}

	c.client = cl
	c.admin = kadm.NewClient(cl)

	return c, nil
}

// запускаем чтение топика и периодический расчёт лага группы до отмены контекста
func (c *Consumer) Run(ctx context.Context) error {
	// дорабатываем текущее in-flight сообщение на независимом контексте и отменяем его только по drainTimeout
	c.workerCtx, c.cancelForce = context.WithCancel(context.WithoutCancel(ctx))

	var bgWG sync.WaitGroup
	if c.metrics != nil {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			c.runLagMonitor(ctx)
		}()
	}

	defer func() {
		c.shutdownWorkers()
		c.client.Close()
		bgWG.Wait()
	}()

	for {
		if ctx.Err() != nil {
			return nil
		}

		fetches := c.client.PollRecords(ctx, defaultMaxPollRecords)
		if fetches.IsClientClosed() {
			return nil
		}

		if errs := fetches.Errors(); len(errs) > 0 {
			for _, fetchErr := range errs {
				if errors.Is(fetchErr.Err, context.Canceled) {
					c.client.AllowRebalance()
					return nil
				}
				if c.logger != nil {
					c.logger.WarnContext(ctx, "kafka fetch error",
						"topic", fetchErr.Topic,
						"partition", fetchErr.Partition,
						"error", fetchErr.Err,
					)
				}
			}
			if fetches.NumRecords() == 0 {
				c.client.AllowRebalance()
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(500 * time.Millisecond):
				}
				continue
			}
		}

		c.dispatch(ctx, fetches)
		c.client.AllowRebalance()
	}
}

func (c *Consumer) dispatch(ctx context.Context, fetches kgo.Fetches) {
	fetches.EachPartition(func(fp kgo.FetchTopicPartition) {
		if len(fp.Records) == 0 {
			return
		}

		key := partitionKey(fp.Topic, fp.Partition)
		c.workersMu.Lock()
		w := c.workers[key]
		c.workersMu.Unlock()
		if w == nil {
			return
		}

		for _, rec := range fp.Records {
			select {
			case <-ctx.Done():
				return
			case <-w.stop:
				return
			case w.ch <- rec:
			}
		}
	})
}

func (c *Consumer) onAssigned(_ context.Context, _ *kgo.Client, assigned map[string][]int32) {
	c.workersMu.Lock()
	defer c.workersMu.Unlock()

	for topic, parts := range assigned {
		for _, part := range parts {
			key := partitionKey(topic, part)
			if _, exists := c.workers[key]; exists {
				continue
			}
			w := &partitionWorker{
				ch:   make(chan *kgo.Record, defaultPartitionBuf),
				stop: make(chan struct{}),
				done: make(chan struct{}),
			}
			c.workers[key] = w
			go c.runPartitionWorker(w)
		}
	}
}

func (c *Consumer) onRevoked(_ context.Context, _ *kgo.Client, revoked map[string][]int32) {
	c.stopAndDrainPartitions(revoked)
}

func (c *Consumer) onLost(_ context.Context, _ *kgo.Client, lost map[string][]int32) {
	c.stopAndDrainPartitions(lost)
}

func (c *Consumer) stopAndDrainPartitions(partitions map[string][]int32) {
	var waiting []*partitionWorker

	c.workersMu.Lock()
	for topic, parts := range partitions {
		for _, part := range parts {
			key := partitionKey(topic, part)
			w, ok := c.workers[key]
			if !ok {
				continue
			}
			delete(c.workers, key)
			close(w.stop)
			waiting = append(waiting, w)
		}
	}
	c.workersMu.Unlock()

	for _, w := range waiting {
		<-w.done
	}
}

func (c *Consumer) shutdownWorkers() {
	c.workersMu.Lock()
	waiting := make([]*partitionWorker, 0, len(c.workers))
	for tp, w := range c.workers {
		delete(c.workers, tp)
		close(w.stop)
		waiting = append(waiting, w)
	}
	c.workersMu.Unlock()

	allDone := make(chan struct{})
	go func() {
		defer close(allDone)
		for _, w := range waiting {
			<-w.done
		}
	}()

	select {
	case <-allDone:
		c.cancelForce()
	case <-time.After(c.drainTimeout):
		c.cancelForce()
		<-allDone
	}
}

func (c *Consumer) runPartitionWorker(w *partitionWorker) {
	defer close(w.done)

	for {
		// проверяем остановку до чтения новой записи, чтобы не начать лишнюю после отзыва партиции
		select {
		case <-w.stop:
			return
		default:
		}

		select {
		case <-w.stop:
			return
		case rec := <-w.ch:
			if rec == nil {
				return
			}
			c.processRecord(rec)
		}
	}
}

func (c *Consumer) processRecord(rec *kgo.Record) {
	msgCtx, cancel := context.WithTimeout(c.workerCtx, c.processTimeout)
	defer cancel()

	if err := c.handler.Handle(msgCtx, rec); err != nil {
		if c.logger != nil {
			c.logger.ErrorContext(msgCtx, "record processing failed without commit",
				"topic", rec.Topic,
				"partition", rec.Partition,
				"offset", rec.Offset,
				"error", err,
			)
		}
		return
	}

	commitCtx, cancelCommit := context.WithTimeout(c.workerCtx, c.commitTimeout)
	defer cancelCommit()

	if err := c.client.CommitRecords(commitCtx, rec); err != nil && c.logger != nil {
		c.logger.ErrorContext(commitCtx, "failed to commit record offset",
			"topic", rec.Topic,
			"partition", rec.Partition,
			"offset", rec.Offset,
			"error", err,
		)
	}
}

func (c *Consumer) runLagMonitor(ctx context.Context) {
	ticker := time.NewTicker(c.lagInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.recordLag(ctx)
		}
	}
}

func (c *Consumer) recordLag(ctx context.Context) {
	reqCtx, cancel := context.WithTimeout(ctx, c.lagInterval)
	defer cancel()

	lags, err := c.admin.Lag(reqCtx, c.group)
	if err != nil {
		if ctx.Err() == nil && c.logger != nil {
			c.logger.DebugContext(ctx, "failed to fetch consumer lag", "group", c.group, "error", err)
		}
		return
	}

	groupLag, ok := lags[c.group]
	if !ok || groupLag.Error() != nil {
		return
	}

	var total int64
	for _, partLag := range groupLag.Lag[c.topic] {
		if partLag.Err == nil && partLag.Lag > 0 {
			total += partLag.Lag
		}
	}
	c.metrics.SetConsumerLag(ctx, total)
}
